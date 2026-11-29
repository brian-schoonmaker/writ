package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/privilege"
)

const reportUsage = `usage: writ report [flags]

Compare what each agent may do on a gateway's upstream with what it actually
did, and suggest the narrowest scopes and policy that would still have
allowed every call.

  writ report                          # the Render gateway, last 14 days
  writ report -url http://localhost:9790 -since 30d
  writ report -json

`

func reportCmd(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, reportUsage); fs.PrintDefaults() }
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	since := fs.String("since", "14d", "how far back to look, e.g. 14d or 36h")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	_ = fs.Parse(args)
	if _, err := privilege.ParseWindow(*since); err != nil {
		return err
	}

	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Get(strings.TrimRight(*adminURL, "/") + "/report/privileges?since=" + url.QueryEscape(*since))
	if err != nil {
		return fmt.Errorf("admin API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return errors.New("this gateway has no report: it needs both -audit-db and -identity-dir")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("admin API: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if *asJSON {
		_, err := os.Stdout.Write(body)
		return err
	}
	var rep privilege.Report
	if err := json.Unmarshal(body, &rep); err != nil {
		return err
	}
	printReport(os.Stdout, rep)
	return nil
}

func printReport(w io.Writer, rep privilege.Report) {
	fmt.Fprintf(w, "Least-privilege report for %q, %s to %s (%d calls)\n\n",
		rep.Upstream, rep.Since.Local().Format("2006-01-02 15:04"), rep.Until.Local().Format("2006-01-02 15:04"), rep.Calls)
	if len(rep.Agents) == 0 {
		fmt.Fprintln(w, "No agents with tokens or calls in this window.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "AGENT\tCAN\tUSED\tCALLS\tDENIED\tVERDICT")
		for _, a := range rep.Agents {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n", a.Agent, a.Granted, a.Used, a.Calls, a.Denied, a.Verdict)
		}
		_ = tw.Flush()
	}
	var n int
	for _, a := range rep.Agents {
		for _, s := range a.Suggestion {
			n++
			printSuggestion(w, n, s)
		}
	}
	for _, s := range rep.Policy {
		n++
		printSuggestion(w, n, s)
	}
	if n == 0 {
		fmt.Fprintln(w, "\nNothing to tighten: every agent used what it was given.")
	}
}

func printSuggestion(w io.Writer, n int, s privilege.Suggestion) {
	if n == 1 {
		fmt.Fprintln(w, "\nSuggestions:")
	}
	fmt.Fprintf(w, "\n%d. %s\n", n, s.Summary)
	if s.Command != "" {
		fmt.Fprintf(w, "   $ %s\n", s.Command)
	}
	for _, line := range strings.Split(s.Patch, "\n") {
		if line != "" {
			fmt.Fprintf(w, "   %s\n", line)
		}
	}
}
