// Command writ is the Writ gateway and its operator CLI.
//
//	writ serve -policy-config opa.yaml -upstream-url http://localhost:8090/mcp -listen 127.0.0.1:8790
//	writ serve -policy-config opa.yaml -upstream-cmd './bin/writ-dev fake'   # stdio, for local MCP clients
//	RENDER_API_KEY=rnd_... writ serve -policy-config opa.yaml -upstream-preset render -listen 127.0.0.1:8792
package main

import (
	"fmt"
	"os"

	"github.com/brian-schoonmaker/writ/internal/version"
)

const usage = `usage: writ <command> [flags]

commands:
  serve    run the gateway in front of one upstream MCP server
  audit    inspect the audit log (writ audit tail)
  policy     test, build, serve, and evaluate policy bundles
  token      issue, list, and revoke agent tokens
  tools      review and accept a server's new and changed tools
  report     least-privilege report: granted vs. used, with suggestions
  scenario   run scenario files against sandboxed gateways (writ scenario run scenarios/)
  lab        serve the scenario lab: a web console and API to try policies in sandboxes
  approvals  list calls waiting for approval
  approvals-site  serve the approvals site for every gateway in a Kubernetes cluster
  approve    approve a waiting call (writ approve <id>)
  deny       deny a waiting call (writ deny <id>)
  admin-token     print a gateway's admin token from its file
  version  print the version

Run "writ <command> -h" for a command's flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "audit":
		err = auditCmd(os.Args[2:])
	case "policy":
		err = policyCmd(os.Args[2:])
	case "token":
		err = tokenCmd(os.Args[2:])
	case "tools":
		err = toolsCmd(os.Args[2:])
	case "report":
		err = reportCmd(os.Args[2:])
	case "scenario":
		err = scenarioCmd(os.Args[2:])
	case "lab":
		err = labCmd(os.Args[2:])
	case "approvals-site":
		err = approvalsSite(os.Args[2:])
	case "approvals":
		err = approvalsCmd(os.Args[2:])
	case "approve":
		err = resolveCmd("approve", os.Args[2:])
	case "deny":
		err = resolveCmd("deny", os.Args[2:])
	case "admin-token":
		err = adminTokenCmd(os.Args[2:])
	case "version":
		fmt.Println("writ", version.String())
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "writ: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "writ:", err)
		os.Exit(1)
	}
}
