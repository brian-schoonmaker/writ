package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/approvalweb"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/httpserve"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sapprove"
	"github.com/brian-schoonmaker/writ/internal/notify"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/stack"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/internal/webui"
)

type approvalsFlags struct {
	listen, url, issuer, clientID, secretEnv, backchannel string
	sites                                                 webui.Sites
}

// newApprovalsSite configures the approvals site.
func newApprovalsSite(f approvalsFlags, store approvalweb.Store, opa *policy.OPA, log *slog.Logger) (*approvalweb.Server, error) {
	if opa == nil {
		return nil, errors.New("the approvals site needs -policy-config: policy decides who may approve")
	}
	if f.issuer == "" {
		return nil, errors.New("the approvals site needs -oidc-issuer: approvers sign in with SSO")
	}
	secret := os.Getenv(f.secretEnv)
	if secret == "" {
		return nil, fmt.Errorf("the approvals site: the OIDC client secret variable %s is not set", f.secretEnv)
	}
	if f.url == "" {
		_, port, err := net.SplitHostPort(f.listen)
		if err != nil {
			return nil, fmt.Errorf("approvals listen address %q: %w", f.listen, err)
		}
		f.url = "http://localhost:" + port
	}
	base, err := url.Parse(strings.TrimRight(f.url, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("approvals URL %q must be an http(s) URL", f.url)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &approvalweb.Server{
		BaseURL: base,
		Issuer:  f.issuer,
		Login: &oidc.Provider{
			Issuer: f.issuer, ClientID: f.clientID, ClientSecret: secret,
			RedirectURL: base.String() + "/callback", Backchannel: f.backchannel,
		},
		Store:  store,
		Policy: opa,
		Key:    key,
		Sites:  f.sites,
		Log:    log,
	}, nil
}

// approvalsSite runs the approvals site on its own, over the cluster's
// AccessRequests (writ approvals-site, in a pod).
func approvalsSite(args []string) error {
	fs := flag.NewFlagSet("approvals-site", flag.ExitOnError)
	listen := fs.String("listen", ":8795", "listen address")
	siteURL := fs.String("url", "", "the site's public URL (links, OIDC redirect base)")
	issuer := fs.String("oidc-issuer", "", "OpenID Connect issuer approvers sign in with")
	clientID := fs.String("oidc-client-id", "writ", "OAuth client ID")
	secretEnv := fs.String("oidc-client-secret-env", "WRIT_OIDC_CLIENT_SECRET", "environment variable holding the OAuth client secret")
	backchannel := fs.String("oidc-backchannel", "", "reach the issuer at this base URL for server-to-server calls")
	policyConfig := fs.String("policy-config", "", "OPA configuration naming the policy bundle (decides who may approve)")
	webhookEnv := fs.String("webhook-env", "", "post requests and decisions to the Slack-compatible webhook URL in this environment variable")
	var sites webui.Sites
	fs.Var(&sites, "site-link", webui.SitesUsage)
	_ = fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *policyConfig == "" {
		return errors.New("-policy-config is required: policy decides who may approve")
	}
	cfg, err := policy.LoadOPAConfig(*policyConfig)
	if err != nil {
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	opa, err := policy.NewOPA(readyCtx, cfg, "writ-approvals")
	if err != nil {
		return err
	}
	defer opa.Close(context.WithoutCancel(ctx))

	kube, err := k8sapi.InCluster()
	if err != nil {
		return err
	}
	store := &k8sapprove.Store{API: kube}
	site, err := newApprovalsSite(approvalsFlags{listen: *listen, url: *siteURL, issuer: *issuer, clientID: *clientID, secretEnv: *secretEnv, backchannel: *backchannel, sites: sites}, store, opa, log)
	if err != nil {
		return err
	}
	if hook := os.Getenv(*webhookEnv); *webhookEnv != "" && hook == "" {
		log.Info("approval notifications disabled: webhook variable is empty", "webhook_env", *webhookEnv)
	} else if *webhookEnv != "" {
		go (&approval.Poller{List: store.List, Notifier: &notify.Webhook{URL: hook}, Link: site.Link, Log: log}).Run(ctx)
		log.Info("approval notifications enabled", "webhook_env", *webhookEnv)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("serving the approvals site for the cluster's AccessRequests", "addr", *listen, "url", site.BaseURL.String(), "oidc_issuer", *issuer)
	return httpserve.UntilDone(ctx, ln, site.Handler())
}

// newDashboard gives the gateway's own approvals site a dashboard: its audit
// log, least-privilege report, and upstream credential. Nil without an
// audit log.
func newDashboard(up upstream.Upstream, st *stack.Stack) *approvalweb.Dashboard {
	l, issuer := st.Audit, st.Issuer
	if l == nil {
		return nil
	}
	d := &approvalweb.Dashboard{
		Upstream: up.Name(),
		Tools:    st.Gateway.Tools,
		Events: func(ctx context.Context, n int) ([]audit.Event, error) {
			return l.List(ctx, audit.Query{Limit: n})
		},
		Counts: func(ctx context.Context, since time.Time) (approvalweb.Counts, error) {
			return approvalweb.CountEvents(ctx, l, since)
		},
		Report: func(ctx context.Context) (privilege.Report, error) {
			tokens := func(context.Context) ([]identity.Record, error) { return nil, nil }
			if issuer != nil {
				tokens = func(ctx context.Context) ([]identity.Record, error) { return issuer.List(ctx, true) }
			}
			return privilege.Build(ctx, up.Name(), l, tokens, 14*24*time.Hour, time.Now)
		},
	}
	if h, ok := up.(*upstream.HTTP); ok {
		if desc, ok := h.Credentials.(upstream.Describer); ok {
			d.Credential = func() *upstream.CredentialStatus { st := desc.Status(); return &st }
		}
	}
	return d
}
