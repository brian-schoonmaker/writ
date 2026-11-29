// Command mcpprobe is a tiny MCP client for checking a server (or the Writ
// gateway) by hand, without an LLM or Node.js.
//
//	mcpprobe -cmd ./bin/fakemcp tools
//	mcpprobe -url http://localhost:8090/mcp call create_item '{"name":"gamma"}'
//	mcpprobe -url https://mcp.example.com/mcp -token "$TOKEN" tools
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `usage:
  mcpprobe (-cmd "<command>" | -url <endpoint>) [-token <bearer>] tools
  mcpprobe (-cmd "<command>" | -url <endpoint>) [-token <bearer>] call <tool> ['<json args>']
`

func main() {
	cmdLine := flag.String("cmd", "", "spawn this command and speak MCP over its stdio")
	url := flag.String("url", "", "streamable HTTP endpoint, e.g. http://localhost:8090/mcp")
	token := flag.String("token", "", "bearer token sent as the Authorization header (HTTP only)")
	timeout := flag.Duration("timeout", 30*time.Second, "overall timeout")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage); flag.PrintDefaults() }
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if err := run(ctx, os.Stdout, *cmdLine, *url, *token, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "mcpprobe:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, w io.Writer, cmdLine, url, token string, args []string) error {
	transport, err := newTransport(cmdLine, url, token)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("missing subcommand (tools | call)")
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "mcpprobe", Version: "0.1.0"}, nil)
	cs, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = cs.Close() }()

	switch args[0] {
	case "tools":
		return listTools(ctx, w, cs)
	case "call":
		if len(args) < 2 {
			return errors.New("call requires a tool name")
		}
		raw := "{}"
		if len(args) > 2 {
			raw = args[2]
		}
		return callTool(ctx, w, cs, args[1], raw)
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func newTransport(cmdLine, url, token string) (mcp.Transport, error) {
	switch {
	case cmdLine != "" && url != "":
		return nil, errors.New("use either -cmd or -url, not both")
	case cmdLine != "":
		fields := strings.Fields(cmdLine)
		c := exec.Command(fields[0], fields[1:]...)
		c.Stderr = os.Stderr
		return &mcp.CommandTransport{Command: c}, nil
	case url != "":
		hc := http.DefaultClient
		if token != "" {
			hc = &http.Client{Transport: bearer{token: token, next: http.DefaultTransport}}
		}
		return &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: hc}, nil
	default:
		return nil, errors.New("one of -cmd or -url is required")
	}
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func listTools(ctx context.Context, w io.Writer, cs *mcp.ClientSession) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TOOL\tREAD-ONLY\tDESTRUCTIVE\tDESCRIPTION")
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return fmt.Errorf("list tools: %w", err)
		}
		ro, de := hints(tool.Annotations)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", tool.Name, ro, de, firstLine(tool.Description))
	}
	return tw.Flush()
}

// hints renders annotations as published, marking absent values with "-"
// rather than applying spec defaults, so a human sees what the server sent.
func hints(a *mcp.ToolAnnotations) (readOnly, destructive string) {
	if a == nil {
		return "-", "-"
	}
	readOnly = fmt.Sprint(a.ReadOnlyHint)
	destructive = "-"
	if a.DestructiveHint != nil {
		destructive = fmt.Sprint(*a.DestructiveHint)
	}
	return readOnly, destructive
}

func callTool(ctx context.Context, w io.Writer, cs *mcp.ClientSession, name, raw string) error {
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return fmt.Errorf("call %s: %w", name, err)
	}

	out := res.StructuredContent
	if out == nil {
		out = res.Content
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	if res.IsError {
		return fmt.Errorf("tool %s returned an error", name)
	}
	return nil
}

// firstLine shortens a description for the table: first line, at most 70 runes.
func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if r := []rune(s); len(r) > 70 {
		s = string(r[:69]) + "…"
	}
	return s
}
