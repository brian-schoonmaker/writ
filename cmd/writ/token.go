package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/identity"
)

const tokenUsage = `usage: writ token <command> [flags]` + //nolint:gosec // help text, not a credential
	`

commands:
  issue    issue a short-lived agent token
  list     list issued tokens (active only; -all for every token)
  revoke   revoke a token by ID (writ token revoke <id>)

Tokens are issued by a gateway's admin API (-url, default $WRIT_ADMIN_URL or
http://localhost:9791) and accepted only by that gateway.

`

func tokenCmd(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, tokenUsage)
		return errors.New("missing token command")
	}
	switch args[0] {
	case "issue":
		return tokenIssue(args[1:])
	case "list":
		return tokenList(args[1:])
	case "revoke":
		return tokenRevoke(args[1:])
	default:
		fmt.Fprint(os.Stderr, tokenUsage)
		return fmt.Errorf("unknown token command %q", args[0])
	}
}

func tokenIssue(args []string) error {
	fs := flag.NewFlagSet("token issue", flag.ExitOnError)
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	agent := fs.String("agent", "", "agent name (required), e.g. deploy-bot")
	forWhom := fs.String("for", "", "person the agent acts for (RFC 8693 sub; the agent becomes act.sub)")
	task := fs.String("task", "", "what the token is for, shown in approvals and the audit log")
	scope := fs.String("scope", "", "comma-separated scopes (required), e.g. render:read or render:write,fake:read")
	ttl := fs.Duration("ttl", identity.DefaultTTL, "lifetime (max 24h)")
	quiet := fs.Bool("q", false, "print only the token")
	_ = fs.Parse(args)
	if *agent == "" || *scope == "" {
		fs.Usage()
		return errors.New("-agent and -scope are required")
	}

	payload, _ := json.Marshal(map[string]any{
		"agent": *agent, "onBehalfOf": *forWhom, "task": *task,
		"scopes": strings.Split(*scope, ","), "ttl": ttl.String(), "issuedBy": os.Getenv("USER"),
	})
	var out struct {
		Token  string          `json:"token"`
		Record identity.Record `json:"record"`
	}
	if err := adminCall(http.MethodPost, strings.TrimRight(*adminURL, "/")+"/tokens", payload, identity.CSRFHeader, &out); err != nil {
		return err
	}
	if *quiet {
		fmt.Println(out.Token)
		return nil
	}
	r := out.Record
	fmt.Fprintf(os.Stderr, "issued %s for agent %s", r.ID, r.Agent)
	if r.OnBehalfOf != "" {
		fmt.Fprintf(os.Stderr, " acting for %s", r.OnBehalfOf)
	}
	fmt.Fprintf(os.Stderr, " (scopes: %s; expires %s)\n", strings.Join(r.Scopes, " "), r.Expires.Local().Format(time.Kitchen))
	fmt.Println(out.Token)
	return nil
}

func tokenList(args []string) error {
	fs := flag.NewFlagSet("token list", flag.ExitOnError)
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	all := fs.Bool("all", false, "include expired and revoked tokens")
	_ = fs.Parse(args)
	q := url.Values{}
	if *all {
		q.Set("all", "1")
	}
	var out struct {
		Tokens []identity.Record `json:"tokens"`
	}
	if err := adminDo(http.MethodGet, strings.TrimRight(*adminURL, "/")+"/tokens?"+q.Encode(), nil, &out); err != nil {
		return err
	}
	if len(out.Tokens) == 0 {
		fmt.Println("no tokens")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAGENT\tFOR\tSCOPES\tEXPIRES\tSTATUS\tTASK")
	for _, r := range out.Tokens {
		status := "active"
		switch {
		case r.Revoked != nil:
			status = "revoked"
		case time.Now().After(r.Expires):
			status = "expired"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Agent, dash(r.OnBehalfOf),
			strings.Join(r.Scopes, ","), r.Expires.Local().Format("15:04:05"), status, short(r.Task, 40))
	}
	return tw.Flush()
}

func tokenRevoke(args []string) error {
	fs := flag.NewFlagSet("token revoke", flag.ExitOnError)
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	// IDs may come before or after the flags: writ token revoke tok_a tok_b -url …
	var ids []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		ids, args = append(ids, args[0]), args[1:]
	}
	_ = fs.Parse(args)
	ids = append(ids, fs.Args()...)
	if len(ids) == 0 {
		return errors.New("usage: writ token revoke <token-id>... (see: writ token list)")
	}
	for _, id := range ids {
		var r identity.Record
		if err := adminCall(http.MethodPost, strings.TrimRight(*adminURL, "/")+"/tokens/"+url.PathEscape(id)+"/revoke", []byte("{}"), identity.CSRFHeader, &r); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		fmt.Printf("revoked %s (agent %s)\n", r.ID, r.Agent)
	}
	return nil
}
