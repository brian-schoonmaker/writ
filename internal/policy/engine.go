package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/open-policy-agent/opa/v1/logging"
	"github.com/open-policy-agent/opa/v1/sdk"
)

// DecisionPath is the Rego rule every Writ policy bundle must define.
const DecisionPath = "/writ/authz/decision"

// ListedPath is the Rego rule that says whether the settings name an upstream.
const ListedPath = "/writ/authz/listed"

// Input is what a policy sees for one tool call.
type Input struct {
	Upstream  string         `json:"upstream"`
	Tool      ToolInput      `json:"tool"`
	Args      map[string]any `json:"args"`
	Resources []Resource     `json:"resources"`
	// Agent is the verified caller, or nil (omitted) for an anonymous call.
	Agent   *Agent `json:"agent,omitempty"`
	Client  string `json:"client"`
	Session string `json:"session"`
}

// Agent is the identity from a verified Writ token.
type Agent struct {
	ID         string   `json:"id"`
	OnBehalfOf string   `json:"on_behalf_of,omitempty"`
	Task       string   `json:"task,omitempty"`
	TokenID    string   `json:"token_id"`
	Scopes     []string `json:"scopes"`
}

// ToolInput describes the called tool.
type ToolInput struct {
	Name  string `json:"name"`
	Class Class  `json:"class"`
}

// Decision is a policy's answer.
type Decision struct {
	Allow bool `json:"allow"`
	// RequireApproval means the call may proceed only if a human approves it
	// within ApprovalTimeout. Allow is false in that case.
	RequireApproval bool          `json:"requireApproval"`
	ApprovalTimeout time.Duration `json:"approvalTimeout"`
	Reasons         []string      `json:"reasons"`
	// ID matches the decision in OPA's decision logs.
	ID string `json:"id"`
	// Revision identifies the policy bundle that decided.
	Revision string `json:"revision"`
}

// Engine makes decisions.
type Engine interface {
	Decide(ctx context.Context, in Input) (Decision, error)
	Close(ctx context.Context)
}

// OPA is an Engine backed by an embedded OPA instance.
type OPA struct {
	opa     *sdk.OPA
	cleanup func() // set by NewOPAFromFS
}

// NewOPA starts an embedded OPA from standard OPA configuration (YAML or
// JSON) and waits until its bundles are loaded, so the gateway never serves
// without a policy. Environment variables in the config are expanded by OPA.
func NewOPA(ctx context.Context, config []byte, id string) (*OPA, error) {
	ready := make(chan struct{})
	opaLog := logging.New()
	opaLog.SetLevel(logging.Warn)
	o, err := sdk.New(ctx, sdk.Options{
		ID:            id,
		Config:        bytes.NewReader(config),
		Logger:        opaLog,
		ConsoleLogger: logging.NewNoOpLogger(),
		Ready:         ready,
	})
	if err != nil {
		return nil, fmt.Errorf("start OPA: %w", err)
	}
	select {
	case <-ready:
		return &OPA{opa: o}, nil
	case <-ctx.Done():
		o.Stop(context.Background())
		return nil, fmt.Errorf("waiting for policy bundle: %w", ctx.Err())
	}
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// LoadOPAConfig reads an OPA config file and expands ${VAR} references from
// the environment, so credentials (e.g. a bundle service token) stay out of
// the file. Comment lines are left alone. An unset variable is an error
// rather than an empty string.
func LoadOPAConfig(path string) ([]byte, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-supplied config path
	if err != nil {
		return nil, fmt.Errorf("policy config: %w", err)
	}
	var missing []string
	lines := bytes.Split(b, []byte("\n"))
	for i, line := range lines {
		if bytes.HasPrefix(bytes.TrimSpace(line), []byte("#")) {
			continue
		}
		lines[i] = envRef.ReplaceAllFunc(line, func(m []byte) []byte {
			name := string(envRef.FindSubmatch(m)[1])
			v, ok := os.LookupEnv(name)
			if !ok {
				missing = append(missing, name)
			}
			return []byte(v)
		})
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("policy config %s: environment variables not set: %s", path, strings.Join(missing, ", "))
	}
	return bytes.Join(lines, []byte("\n")), nil
}

// ErrNoDecision means the bundle doesn't define DecisionPath or returned
// something other than {"allow": bool, "reasons": [...]}.
var ErrNoDecision = errors.New("policy bundle produced no valid decision")

// Decide implements Engine. Callers must treat an error as a denial.
func (o *OPA) Decide(ctx context.Context, in Input) (Decision, error) {
	return o.DecideAt(ctx, in, time.Now())
}

// DecideAt is Decide for a policy that thinks it's another time.
func (o *OPA) DecideAt(ctx context.Context, in Input, now time.Time) (Decision, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: now, Path: DecisionPath, Input: in})
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate policy: %w", err)
	}
	d, err := decisionFrom(res)
	if err != nil {
		return d, err
	}
	m := res.Result.(map[string]any) // decisionFrom checked it
	d.RequireApproval, _ = m["require_approval"].(bool)
	if d.Allow && d.RequireApproval {
		return Decision{ID: d.ID, Revision: d.Revision}, fmt.Errorf("%w: allow and require_approval are both true", ErrNoDecision)
	}
	var secs float64
	switch v := m["approval_timeout_seconds"].(type) {
	case json.Number:
		secs, _ = v.Float64()
	case float64:
		secs = v
	}
	if secs > 0 {
		d.ApprovalTimeout = time.Duration(secs * float64(time.Second))
	}
	return d, nil
}

// decisionFrom reads the part every Writ decision has:
// {"allow": bool, "reasons": [string]}.
func decisionFrom(res *sdk.DecisionResult) (Decision, error) {
	d := Decision{ID: res.ID, Reasons: []string{}}
	for _, b := range res.Provenance.Bundles {
		d.Revision = b.Revision
	}
	m, ok := res.Result.(map[string]any)
	if !ok {
		return d, ErrNoDecision
	}
	if d.Allow, ok = m["allow"].(bool); !ok {
		return d, ErrNoDecision
	}
	reasons, _ := m["reasons"].([]any)
	for _, r := range reasons {
		if s, ok := r.(string); ok {
			d.Reasons = append(d.Reasons, s)
		}
	}
	return d, nil
}

// Lists reports whether the policy's settings name an upstream. The default
// policy denies every call to one they don't. A policy without the rule is
// taken to.
func (o *OPA) Lists(ctx context.Context, upstream string) (bool, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: time.Now(), Path: ListedPath, Input: map[string]any{"upstream": upstream}})
	if sdk.IsUndefinedErr(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("evaluate policy: %w", err)
	}
	return res.Result != false, nil
}

// Close implements Engine.
func (o *OPA) Close(ctx context.Context) {
	o.opa.Stop(ctx)
	if o.cleanup != nil {
		o.cleanup()
	}
}
