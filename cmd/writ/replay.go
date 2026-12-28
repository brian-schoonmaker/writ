package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/replay"
	"github.com/brian-schoonmaker/writ/internal/visible"
)

const replayUsage = `usage: writ policy replay [flags]

Ask the policy in a directory about calls that agents already made, and show
those it would treat differently. Run it before you publish a change. It reads
the gateway's audit log and tokens, and changes nothing.

  writ policy replay                                 # the Render gateway, last 14 days
  writ policy replay -settings production.json -since 30d
  writ policy replay -url http://localhost:9790 -json

`

func policyReplay(args []string) error {
	fs := flag.NewFlagSet("policy replay", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, replayUsage); fs.PrintDefaults() }
	dir := fs.String("dir", "policies", "policy directory")
	settings := fs.String("settings", "", settingsHelp)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	window := fs.String("since", "14d", "how far back to look, e.g. 14d or 36h")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	_ = fs.Parse(args)
	back, err := privilege.ParseWindow(*window)
	if err != nil {
		return err
	}
	gw, err := admin()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	engine, revision, err := policy.NewOPAFromDir(startCtx, *dir, *settings, "writ-policy-replay")
	if err != nil {
		return err
	}
	defer engine.Close(context.WithoutCancel(ctx))

	var issued struct {
		Tokens []identity.Record `json:"tokens"`
	}
	// A gateway without tokens has only anonymous calls.
	if err := gw.get(ctx, "/tokens", url.Values{"all": {"1"}}, &issued); err != nil && !errors.Is(err, errNoSuchEndpoint) {
		return err
	}
	until := time.Now()
	rep, err := replay.Run(ctx, engine, gatewayEvents{gw}, issued.Tokens, until.Add(-back), until)
	if err != nil {
		return err
	}
	rep.Revision = revision
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rep)
	}
	printReplay(os.Stdout, *dir, rep)
	return nil
}

// maxReplayRows keeps the changes that matter most on one screen.
const maxReplayRows = 20

func printReplay(w io.Writer, dir string, rep replay.Report) {
	const day = "2006-01-02 15:04"
	fmt.Fprintf(w, "%s from %s to %s, decided by the policy in %s (revision %s)\n\n",
		count(rep.Replayed, "call"), rep.Since.Local().Format(day), rep.Until.Local().Format(day), dir, rep.Revision)
	if rep.Replayed > 0 && len(rep.Changes) == 0 {
		fmt.Fprintln(w, "Every one comes out the same.")
	}
	if len(rep.Changes) > 0 {
		fmt.Fprintf(w, "%d the same, %d different:\n\n", rep.Same, rep.Replayed-rep.Same)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "THEN\tNOW\tCALLS\tWHO\tTOOL\tLAST\tWHY")
		for i, c := range rep.Changes {
			if i == maxReplayRows {
				break
			}
			caller := "(no token)"
			if c.Agent != "" {
				caller = who(c.Agent, c.OnBehalfOf, "")
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", c.Then, c.Now, c.Calls, caller, visible.Line(c.Tool), c.Last.Local().Format(day), dash(visible.Line(c.Reasons)))
		}
		_ = tw.Flush()
		if n := len(rep.Changes) - maxReplayRows; n > 0 {
			fmt.Fprintf(w, "… and %s more (-json has them all)\n", count(n, "row"))
		}
		fmt.Fprintln(w, "\nWHY is the reason the call is stopped now, or was stopped then.")
	}
	if rep.Undecided > 0 {
		fmt.Fprintf(w, "\nLeft out: %s that no policy decided, such as those over a limit or to a held tool.\n", count(rep.Undecided, "call"))
	}
	if rep.NoToken > 0 {
		fmt.Fprintf(w, "\nLeft out: %s made with a token that is no longer on record.\n", count(rep.NoToken, "call"))
	}
	if rep.Incomplete > 0 {
		fmt.Fprintf(w, "\nThe audit log doesn't have all of %s: arguments it hides or shortens, or a target that wasn't looked up. Rules that read those may decide differently.\n", count(rep.Incomplete, "call"))
	}
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
