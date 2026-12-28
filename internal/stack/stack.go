// Package stack puts a gateway together: tool profile, audit log, tracing,
// agent tokens, and policy, in the order they must be installed. writ serve
// and the scenario lab both build on it, so what the lab shows is what a
// deployed gateway does.
package stack

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/toolpin"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// resolverTTL is how long a looked-up resource is trusted. An approved call
// is always looked up again.
const resolverTTL = 30 * time.Second

// Config says what to build. Empty fields leave their part out.
type Config struct {
	Upstream upstream.Upstream
	// Render applies Render's tool classes and target lookups.
	Render bool
	// ToolClasses says what tools do, by name, over what the upstream (or
	// the Render adapter) says.
	ToolClasses map[string]policy.Class
	// AuditDB records every call in this SQLite file, signed with AuditKey
	// (default: audit-signing.key next to it).
	AuditDB, AuditKey string
	// IdentityDir holds the token signing key and the issued tokens.
	IdentityDir string
	// ToolsFile keeps the accepted tool definitions (default: tools.json in
	// IdentityDir; without either they last as long as the stack).
	ToolsFile string
	// Limits is how much each agent may ask of the gateway.
	Limits gateway.Limits
	// Policy starts the policy engine. It runs after the audit log and
	// tokens are open, so their errors come first and fast.
	Policy func(context.Context) (*policy.OPA, error)
	Log    *slog.Logger
}

// Stack is a gateway and its parts. Set up approvals (EnableApprovals) and
// call Gateway.WaitReady before serving Gateway.HTTPHandler(Issuer).
type Stack struct {
	Gateway *gateway.Gateway
	Audit   *audit.SQLite    // nil without AuditDB
	Issuer  *identity.Issuer // nil without IdentityDir
	Policy  *policy.OPA      // nil without Policy
}

// Open builds a stack. Close it when done.
func Open(ctx context.Context, cfg Config) (_ *Stack, err error) {
	if err := policy.CheckToolClasses(cfg.ToolClasses); err != nil {
		return nil, err
	}
	if err := cfg.Limits.Check(); err != nil {
		return nil, err
	}
	s := &Stack{Gateway: gateway.New(cfg.Upstream, cfg.Log)}
	s.Gateway.SetLimits(cfg.Limits)
	defer func() {
		if err != nil {
			_ = s.Close()
		}
	}()
	if cfg.Render {
		s.Gateway.SetProfile(render.Profile())
		s.Gateway.SetResolver(render.NewResolver(resolverTTL))
	}
	s.Gateway.SetToolClasses(cfg.ToolClasses)

	toolsFile := cfg.ToolsFile
	if toolsFile == "" && cfg.IdentityDir != "" {
		// Before the issuer opens, which would create it.
		if err := os.MkdirAll(cfg.IdentityDir, 0o700); err != nil {
			return nil, err
		}
		toolsFile = filepath.Join(cfg.IdentityDir, toolpin.FileName)
	}
	pins, err := toolpin.Open(toolsFile)
	if err != nil {
		return nil, err
	}
	s.Gateway.PinTools(pins)
	if toolsFile == "" {
		cfg.Log.Warn("accepted tool definitions aren't saved, so a server that changes its tools while the gateway is stopped goes unnoticed; set -identity-dir or -tools-file")
	}

	if cfg.AuditDB != "" {
		// The file first, so an unusable audit path is reported as such.
		if s.Audit, err = audit.Open(cfg.AuditDB); err != nil {
			return nil, err
		}
		keyPath := cfg.AuditKey
		if keyPath == "" {
			keyPath = filepath.Join(filepath.Dir(cfg.AuditDB), "audit-signing.key")
		}
		key, err := identity.LoadOrCreateKey(keyPath)
		if err != nil {
			return nil, fmt.Errorf("audit signing key: %w", err)
		}
		s.Audit.SetSigningKey(key)
		n, unverified, err := s.Audit.SealOpen(ctx)
		if err != nil {
			return nil, fmt.Errorf("seal unfinished audit events: %w", err)
		}
		if n > 0 {
			cfg.Log.Warn("sealed audit events left unfinished by an earlier run", "count", n)
		}
		if unverified > 0 {
			cfg.Log.Error("some audit events were added or changed outside the gateway while it was stopped; they're marked unverified", "count", unverified)
		}
		s.Gateway.EnableAudit(s.Audit)
		cfg.Log.Info("audit log enabled", "path", cfg.AuditDB, "head", s.Audit.Head().String(), "signing_key", keyPath)
	}
	// After EnableAudit: outermost, so audit events record the trace ID.
	s.Gateway.Server().AddReceivingMiddleware(telemetry.Middleware(cfg.Upstream.Name()))

	if cfg.IdentityDir != "" {
		s.Issuer, err = identity.Open(filepath.Join(cfg.IdentityDir, "signing.key"), filepath.Join(cfg.IdentityDir, "tokens.db"), "writ:"+cfg.Upstream.Name())
		if err != nil {
			return nil, err
		}
		cfg.Log.Info("agent tokens enabled", "audience", s.Issuer.Audience())
	}
	if cfg.Policy != nil {
		if s.Policy, err = cfg.Policy(ctx); err != nil {
			return nil, err
		}
		s.Gateway.EnablePolicy(s.Policy)
		s.Gateway.FilterTools(s.Policy)
		cfg.Log.Info("policy enabled")
		// Not fatal: on Kubernetes the gateway may start before its policy
		// arrives, and it picks up a corrected one without a restart.
		name := cfg.Upstream.Name()
		if listed, err := s.Policy.Lists(ctx, name); err != nil {
			cfg.Log.Warn("could not tell whether the policy lists the upstream", "error", err)
		} else if !listed {
			cfg.Log.Error("the policy settings don't list this upstream, so every call will be denied; add it under upstreams, or correct -upstream-name", "missing", "upstreams."+name)
		}
	}
	return s, nil
}

// Close stops the gateway and releases its files.
func (s *Stack) Close() error {
	var errs []error
	errs = append(errs, s.Gateway.Close())
	if s.Policy != nil {
		s.Policy.Close(context.Background())
	}
	if s.Issuer != nil {
		errs = append(errs, s.Issuer.Close())
	}
	if s.Audit != nil {
		errs = append(errs, s.Audit.Close())
	}
	return errors.Join(errs...)
}
