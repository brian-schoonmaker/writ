package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/brian-schoonmaker/writ/internal/httpserve"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

const policyUsage = `usage: writ policy <command> [flags]

commands:
  test    run the Rego unit tests in a policy directory
  build   package a policy directory as an OPA bundle (bundle.tar.gz)
  serve   serve a policy directory as an OPA bundle service (development)
  eval    evaluate one tool call against a policy directory
  replay  show which past calls a policy directory would treat differently

All commands default to -dir policies.

`

const settingsHelp = "JSON file of settings merged over writ/data.json, e.g. deploy/opa/simulators.json"

func policyCmd(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, policyUsage)
		return errors.New("missing policy command")
	}
	switch args[0] {
	case "test":
		return policyTest(args[1:])
	case "build":
		return policyBuild(args[1:])
	case "serve":
		return policyServe(args[1:])
	case "eval":
		return policyEval(args[1:])
	case "replay":
		return policyReplay(args[1:])
	default:
		fmt.Fprint(os.Stderr, policyUsage)
		return fmt.Errorf("unknown policy command %q", args[0])
	}
}

func policyTest(args []string) error {
	fs := flag.NewFlagSet("policy test", flag.ExitOnError)
	dir := fs.String("dir", "policies", "policy directory")
	_ = fs.Parse(args)

	results, err := tester.Run(context.Background(), *dir)
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range results {
		status := "PASS"
		if !r.Pass() {
			status, failed = "FAIL", failed+1
		}
		fmt.Printf("%s  %s.%s\n", status, r.Package, r.Name)
		if r.Error != nil {
			fmt.Printf("      %v\n", r.Error)
		}
	}
	fmt.Printf("%d/%d policy tests passed\n", len(results)-failed, len(results))
	if failed > 0 {
		return fmt.Errorf("%d policy tests failed", failed)
	}
	return nil
}

func policyBuild(args []string) error {
	fs := flag.NewFlagSet("policy build", flag.ExitOnError)
	dir := fs.String("dir", "policies", "policy directory")
	out := fs.String("out", "bundle.tar.gz", "output file")
	settings := fs.String("settings", "", settingsHelp)
	_ = fs.Parse(args)

	tarball, rev, err := policy.BuildBundle(*dir, *settings)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(*out, tarball, 0o600); err != nil {
		return err
	}
	fmt.Printf("wrote %s (revision %s, %d bytes)\n", *out, rev, len(tarball))
	return nil
}

func policyServe(args []string) error {
	fs := flag.NewFlagSet("policy serve", flag.ExitOnError)
	dir := fs.String("dir", "policies", "policy directory")
	listen := fs.String("listen", "127.0.0.1:8181", "listen address")
	settings := fs.String("settings", "", settingsHelp)
	_ = fs.Parse(args)

	_, rev, err := policy.BuildBundle(*dir, *settings)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "serving %s as an OPA bundle on %s (revision %s; rebuilt on every request)\n", *dir, *listen, rev)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	return httpserve.UntilDone(ctx, ln, &policy.BundleServer{Dir: *dir, Settings: *settings})
}

func policyEval(args []string) error {
	fs := flag.NewFlagSet("policy eval", flag.ExitOnError)
	dir := fs.String("dir", "policies", "policy directory")
	upstreamName := fs.String("upstream", "render", "upstream name")
	tool := fs.String("tool", "", "tool name (required)")
	class := fs.String("class", "", "tool class: read, write, destructive, unknown (required)")
	argsJSON := fs.String("args", "{}", "tool arguments as a JSON object")
	resourcesJSON := fs.String("resources", "[]", `resolved targets as a JSON array, e.g. [{"type":"service","id":"srv-1","environmentId":"evm-1","resolved":true}]`)
	scopes := fs.String("scope", "*", "the calling agent's token scopes, comma-separated")
	forWhom := fs.String("for", "someone", `the person the agent acts for; "" for nobody, and then calls that need approval are denied`)
	settings := fs.String("settings", "", settingsHelp)
	anonymous := fs.Bool("anonymous", false, "evaluate a call without a token")
	_ = fs.Parse(args)
	if *tool == "" || *class == "" {
		return errors.New("-tool and -class are required")
	}

	in := policy.Input{Upstream: *upstreamName, Tool: policy.ToolInput{Name: *tool, Class: policy.Class(*class)}, Client: "writ-policy-eval"}
	if !*anonymous {
		in.Agent = &policy.Agent{ID: "writ-policy-eval", OnBehalfOf: *forWhom, Scopes: strings.Split(*scopes, ",")}
	}
	if err := json.Unmarshal([]byte(*argsJSON), &in.Args); err != nil {
		return fmt.Errorf("-args must be a JSON object: %w", err)
	}
	if err := json.Unmarshal([]byte(*resourcesJSON), &in.Resources); err != nil {
		return fmt.Errorf("-resources must be a JSON array: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	engine, _, err := policy.NewOPAFromDir(ctx, *dir, *settings, "writ-policy-eval")
	if err != nil {
		return err
	}
	defer engine.Close(context.Background())
	d, err := engine.Decide(ctx, in)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	out := map[string]any{"allow": d.Allow, "require_approval": d.RequireApproval, "reasons": d.Reasons, "revision": d.Revision}
	if d.RequireApproval {
		out["approval_timeout"] = d.ApprovalTimeout.String()
	}
	return enc.Encode(out)
}
