// Command writ-dev is for developing and trying Writ, not for production: a
// small MCP client, and offline stand-ins for the services around a gateway.
//
//	writ-dev tools -url http://localhost:8791/mcp
//	writ-dev call -url http://localhost:8791/mcp -token "$TOKEN" get_service '{"serviceId":"srv-sim-staging-api"}'
//	writ-dev fake                 # an MCP server over stdio
//	writ-dev fake -listen :8090   # or over HTTP, at http://localhost:8090/mcp
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

const usage = `usage: writ-dev <command> [flags]   (development only)

An MCP client, to check a server or a gateway by hand:
  tools    list a server's tools
  call     call a tool: writ-dev call -url URL TOOL ['JSON ARGS']

Offline stand-ins:
  fake     a small MCP server, over stdio or HTTP
  render   the Render MCP server, with made-up data
  idp      an identity provider where you sign in by picking a user
  inbox    shows the messages a Slack webhook would get

Run "writ-dev <command> -h" for a command's flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	commands := map[string]func(context.Context, []string) error{
		"tools": toolsCmd, "call": callCmd, "fake": fakeCmd, "render": renderCmd, "idp": idpCmd, "inbox": inboxCmd,
	}
	name := os.Args[1]
	run, ok := commands[name]
	switch {
	case name == "-h" || name == "-help" || name == "--help" || name == "help":
		fmt.Print(usage)
		return
	case !ok:
		fmt.Fprintf(os.Stderr, "writ-dev: unknown command %q\n\n%s", name, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintf(os.Stderr, "writ-dev %s: %v\n", name, err)
		stop()
		os.Exit(1) //nolint:gocritic // stop has run
	}
}
