package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/visible"
)

func approvalsCmd(args []string) error {
	fs := flag.NewFlagSet("approvals", flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	status := fs.String("status", "pending", "pending, approved, denied, expired, canceled, or all")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)

	c, err := admin()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *status != "all" {
		q.Set("status", *status)
	}
	var body struct {
		Approvals []approval.Request `json:"approvals"`
	}
	if err := c.get(context.Background(), "/approvals", q, &body); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(body.Approvals)
	}
	if len(body.Approvals) == 0 {
		fmt.Printf("no %s approvals\n", *status)
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tTOOL\tUPSTREAM\tWHO\tEXPIRES IN\tAPPROVER\tREASON")
	for _, a := range body.Approvals {
		left := "-"
		if a.Status == approval.Pending {
			left = time.Until(a.Expires).Round(time.Second).String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.Status, visible.Line(a.Tool), a.Upstream,
			who(a.Agent, a.OnBehalfOf, a.Client), left, dash(visible.Line(a.Approver)), short(visible.Line(strings.Join(a.Reasons, "; ")), 80))
	}
	return tw.Flush()
}

func resolveCmd(action string, args []string) error {
	fs := flag.NewFlagSet(action, flag.ExitOnError)
	admin := adminFlags(fs, defaultAdminURL(), adminURLHelp)
	as := fs.String("as", os.Getenv("USER"), "who is deciding, by email; the approver policy must allow them")
	comment := fs.String("comment", "", "optional comment shown to the agent and recorded")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: writ %s <approval-id> [flags]\n", action)
		fs.PrintDefaults()
	}
	// Accept the ID before or after flags.
	var id string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	_ = fs.Parse(args)
	if id == "" && fs.NArg() > 0 {
		id = fs.Arg(0)
	}
	if id == "" {
		fs.Usage()
		return errors.New("missing approval ID (see: writ approvals)")
	}

	c, err := admin()
	if err != nil {
		return err
	}
	var req approval.Request
	if err := c.post(context.Background(), "/approvals/"+url.PathEscape(id)+"/"+action, map[string]string{"approver": *as, "comment": *comment}, &req); err != nil {
		return err
	}
	fmt.Printf("%s %s: %s by %s\n", req.ID, visible.Line(req.Tool), req.Status, visible.Line(req.Approver))
	return nil
}
