package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

const scenarioUsage = `usage: writ scenario run [flags] <file or directory>...

Run scenarios against sandboxed gateways. Each scenario starts its own
gateway from its setup file (in a temporary directory) and checks every
step's expectations. Exits 1 if any scenario fails. Setups that use real MCP
servers connect to them; -servers lists the ones used by name.

  writ scenario run scenarios/                       # every scenario in a directory
  writ scenario run scenarios/02-sso-approval.yaml   # one scenario
  writ scenario run -json scenarios/ | jq            # results as JSON

`

func scenarioCmd(args []string) error {
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprint(os.Stderr, scenarioUsage)
		return errors.New(`expected "writ scenario run"`)
	}
	fs := flag.NewFlagSet("scenario run", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, scenarioUsage); fs.PrintDefaults() }
	asJSON := fs.Bool("json", false, "print results as JSON (one object per scenario)")
	verbose := fs.Bool("v", false, "show every check and each call's result text")
	serversFile := fs.String("servers", "", "YAML file listing the real MCP servers setups use by name (as for writ lab)")
	_ = fs.Parse(args[1:])
	if fs.NArg() == 0 {
		fs.Usage()
		return errors.New("name at least one scenario file or directory")
	}
	files, err := lab.FindScenarios(fs.Args())
	if err != nil {
		return err
	}

	servers, err := loadServers(*serversFile)
	if err != nil {
		return err
	}
	servers.AllowURLs = true

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Once stopping, a second Ctrl-C ends the program as usual.
	context.AfterFunc(ctx, stop)

	ran, failed := 0, 0
	enc := json.NewEncoder(os.Stdout)
	for _, f := range files {
		l, err := lab.LoadScenarioFile(f)
		ran++
		var res *lab.Result
		if err != nil {
			res = &lab.Result{Scenario: f, Error: err.Error(), Steps: []lab.StepResult{}}
		} else {
			res = lab.RunWith(ctx, l.Setup, l.Scenario, lab.Options{Servers: servers})
		}
		if !res.Passed {
			failed++
		}
		if *asJSON {
			_ = enc.Encode(res)
		} else {
			printResult(os.Stdout, f, res, *verbose)
		}
		if ctx.Err() != nil {
			break
		}
	}
	if !*asJSON {
		fmt.Printf("\n%d of %d scenarios passed.\n", ran-failed, len(files))
	}
	if ctx.Err() != nil {
		return fmt.Errorf("stopped after %d of %d scenario(s)", ran, len(files))
	}
	if failed > 0 {
		return fmt.Errorf("%d scenario(s) failed", failed)
	}
	return nil
}

func printResult(w io.Writer, file string, res *lab.Result, verbose bool) {
	mark := "PASS"
	if !res.Passed {
		mark = "FAIL"
	}
	fmt.Fprintf(w, "%s %s  (setup %s, %dms)  %s\n", mark, res.Scenario, res.Setup, res.DurationMS, file)
	if res.Error != "" {
		fmt.Fprintf(w, "     error: %s\n", strings.ReplaceAll(res.Error, "\n", "\n            "))
	}
	for _, s := range res.Steps {
		sym := "✓"
		if s.Status != lab.StatusPassed {
			sym = "✗"
		}
		line := fmt.Sprintf("  %s %d. %s", sym, s.Index+1, s.Name)
		if c := s.Call; c != nil {
			line += "  → " + c.Outcome
			if c.Decision != "" {
				line += " (" + c.Decision + ")"
			}
		}
		if len(s.Refused) > 0 {
			line += "  → refused: " + strings.Join(s.Refused, "; ")
		}
		if a := s.Audit; a != nil {
			if a.OK {
				line += fmt.Sprintf("  → %d events, chain intact", a.Sealed)
			} else {
				line += fmt.Sprintf("  → %d problem(s)", len(a.Problems)+a.More)
			}
		}
		fmt.Fprintln(w, line)
		if s.Error != "" {
			fmt.Fprintf(w, "       error: %s\n", s.Error)
		}
		for _, c := range s.Checks {
			if !c.OK || verbose {
				fmt.Fprintf(w, "       %s %s: want %q, got %q\n", map[bool]string{true: "ok  ", false: "FAIL"}[c.OK], c.What, c.Want, c.Got)
			}
		}
		if verbose && s.Call != nil && s.Call.Text != "" {
			fmt.Fprintf(w, "       text: %s\n", short(strings.ReplaceAll(s.Call.Text, "\n", " "), 160))
		}
	}
}
