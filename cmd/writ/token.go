package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/visible"
)

const tokenUsage = `usage: writ token <command> [flags]` + //nolint:gosec // help text, not a credential
	`

commands:
  issue    issue a short-lived agent token
  list     list issued tokens (active only; -all for every token)
  revoke   revoke a token by ID (writ token revoke <id>)

Tokens are issued by a gateway's admin API (-url, default $WRIT_ADMIN_URL or
http://localhost:9791) and accepted only by that gateway. The admin API needs
the gateway's admin token: $WRIT_ADMIN_TOKEN or -admin-token-file.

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
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	agent := fs.String("agent", "", "agent name (required), e.g. deploy-bot")
	forWhom := fs.String("for", "", "person the agent acts for (RFC 8693 sub; the agent becomes act.sub); they can't approve its calls, and without one, calls that need approval are denied")
	task := fs.String("task", "", "what the token is for, shown in approvals and the audit log")
	scope := fs.String("scope", "", "comma-separated scopes (required), e.g. render:read, render/list_logs for one tool, or either with @staging for one environment")
	ttl := fs.Duration("ttl", identity.DefaultTTL, "lifetime (max 24h)")
	quiet := fs.Bool("q", false, "print only the token")
	_ = fs.Parse(args)
	if *agent == "" || *scope == "" {
		fs.Usage()
		return errors.New("-agent and -scope are required")
	}

	c, err := admin()
	if err != nil {
		return err
	}
	grant := map[string]any{
		"agent": *agent, "onBehalfOf": *forWhom, "task": *task,
		"scopes": strings.Split(*scope, ","), "ttl": ttl.String(), "issuedBy": os.Getenv("USER"),
	}
	var out struct {
		Token  string          `json:"token"`
		Record identity.Record `json:"record"`
	}
	if err := c.post(context.Background(), "/tokens", grant, &out); err != nil {
		return err
	}
	if *quiet {
		fmt.Println(out.Token)
		return nil
	}
	r := out.Record
	fmt.Fprintf(os.Stderr, "issued %s for agent %s", r.ID, visible.Line(r.Agent))
	if r.OnBehalfOf != "" {
		fmt.Fprintf(os.Stderr, " acting for %s", r.OnBehalfOf)
	}
	fmt.Fprintf(os.Stderr, " (scopes: %s; expires %s)\n", strings.Join(r.Scopes, " "), r.Expires.Local().Format(time.Kitchen))
	fmt.Println(out.Token)
	return nil
}

func tokenList(args []string) error {
	fs := flag.NewFlagSet("token list", flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	all := fs.Bool("all", false, "include expired and revoked tokens")
	_ = fs.Parse(args)
	c, err := admin()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *all {
		q.Set("all", "1")
	}
	var out struct {
		Tokens []identity.Record `json:"tokens"`
	}
	if err := c.get(context.Background(), "/tokens", q, &out); err != nil {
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
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, visible.Line(r.Agent), dash(visible.Line(r.OnBehalfOf)),
			strings.Join(r.Scopes, ","), r.Expires.Local().Format("15:04:05"), status, short(visible.Line(r.Task), 40))
	}
	return tw.Flush()
}

func tokenRevoke(args []string) error {
	fs := flag.NewFlagSet("token revoke", flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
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
	c, err := admin()
	if err != nil {
		return err
	}
	for _, id := range ids {
		var r identity.Record
		if err := c.post(context.Background(), "/tokens/"+url.PathEscape(id)+"/revoke", nil, &r); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		fmt.Printf("revoked %s (agent %s)\n", r.ID, visible.Line(r.Agent))
	}
	return nil
}
