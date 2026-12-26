package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

type upstreamFlags struct {
	name, preset, url, cmd, tokenEnv string
	cmdEnv                           []string                  // variables to pass to cmd
	creds                            upstream.CredentialSource // from credentialSource; nil: none, or the preset's default
}

type credentialFlags struct {
	tokenEnv, tokenFile, oauthURL, oauthID, oauthSecretEnv, oauthScope string
}

// credentialSource builds the upstream credential from at most one of the
// -upstream-token-env, -upstream-token-file, and -upstream-oauth-* flags.
func credentialSource(f credentialFlags, log *slog.Logger) (upstream.CredentialSource, error) {
	set := 0
	for _, v := range []string{f.tokenEnv, f.tokenFile, f.oauthURL} {
		if v != "" {
			set++
		}
	}
	if set > 1 {
		return nil, errors.New("use one of -upstream-token-env, -upstream-token-file, or -upstream-oauth-token-url")
	}
	switch {
	case f.tokenFile != "":
		return &upstream.FileToken{Path: f.tokenFile, Log: log}, nil
	case f.oauthURL != "":
		secret := os.Getenv(f.oauthSecretEnv)
		if f.oauthID == "" || secret == "" {
			return nil, fmt.Errorf("-upstream-oauth-token-url needs -upstream-oauth-client-id and the secret in $%s", f.oauthSecretEnv)
		}
		return &upstream.OAuthToken{TokenURL: f.oauthURL, ClientID: f.oauthID, ClientSecret: secret, Scope: f.oauthScope, Log: log}, nil
	case f.tokenEnv != "":
		return upstream.EnvToken{Var: f.tokenEnv}, nil
	}
	return nil, nil
}

func newUpstream(f upstreamFlags) (upstream.Upstream, error) {
	if f.url != "" && f.cmd != "" {
		return nil, errors.New("use either -upstream-url or -upstream-cmd, not both")
	}
	if len(f.cmdEnv) > 0 && f.cmd == "" {
		return nil, errors.New("-upstream-env needs -upstream-cmd: only a process has an environment")
	}

	var up upstream.Upstream
	switch f.preset {
	case "render":
		if f.cmd != "" {
			// A local Render MCP stand-in over stdio (e.g. "rendersim" with
			// RENDERSIM_STDIO=1): Render's tool profile and resolver still apply.
			if f.creds != nil {
				return nil, errors.New("-upstream-preset render with -upstream-cmd takes no credentials")
			}
			name := f.name
			if name == "" {
				name = render.UpstreamName
			}
			return upstream.NewCommand(name, f.cmd, f.cmdEnv)
		}
		r := render.NewUpstream(render.Options{Endpoint: f.url, TokenEnv: f.tokenEnv, Credentials: f.creds})
		if f.name != "" {
			r.ID = f.name
		}
		up = r
	case "":
		name := f.name
		if name == "" {
			name = "upstream"
		}
		switch {
		case f.url != "":
			up = &upstream.HTTP{ID: name, Endpoint: f.url, Credentials: f.creds}
		case f.cmd != "":
			if f.creds != nil {
				return nil, errors.New("upstream credentials need an HTTP upstream (-upstream-url)")
			}
			c, err := upstream.NewCommand(name, f.cmd, f.cmdEnv)
			if err != nil {
				return nil, err
			}
			up = c
		default:
			return nil, errors.New("one of -upstream-url, -upstream-cmd, or -upstream-preset is required")
		}
	default:
		return nil, fmt.Errorf("unknown -upstream-preset %q (known: render)", f.preset)
	}

	// Fail fast on a missing credential instead of retrying at startup.
	if h, ok := up.(*upstream.HTTP); ok && h.Credentials != nil {
		if _, err := h.Credentials.Token(context.Background()); err != nil {
			return nil, fmt.Errorf("upstream %s credentials: %w", h.ID, err)
		}
	}
	return up, nil
}
