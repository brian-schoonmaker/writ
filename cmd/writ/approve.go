package main

import (
	"bytes"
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

	"github.com/brian-schoonmaker/writ/internal/approval"
)

// defaultAdminURL is the Render gateway's admin API in docker-compose.yml.
func defaultAdminURL() string {
	if u := os.Getenv("WRIT_ADMIN_URL"); u != "" {
		return u
	}
	return "http://localhost:9791"
}

func approvalsCmd(args []string) error {
	fs := flag.NewFlagSet("approvals", flag.ExitOnError)
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	status := fs.String("status", "pending", "pending, approved, denied, expired, canceled, or all")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)

	q := url.Values{}
	if *status != "all" {
		q.Set("status", *status)
	}
	var body struct {
		Approvals []approval.Request `json:"approvals"`
	}
	if err := adminDo(http.MethodGet, strings.TrimRight(*adminURL, "/")+"/approvals?"+q.Encode(), nil, &body); err != nil {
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
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.Status, a.Tool, a.Upstream,
			who(a.Agent, a.OnBehalfOf, a.Client), left, dash(a.Approver), short(strings.Join(a.Reasons, "; "), 80))
	}
	return tw.Flush()
}

func resolveCmd(action string, args []string) error {
	fs := flag.NewFlagSet(action, flag.ExitOnError)
	adminURL := fs.String("url", defaultAdminURL(), "gateway admin API base URL ($WRIT_ADMIN_URL)")
	as := fs.String("as", os.Getenv("USER"), "approver name recorded in the audit log")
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

	payload, _ := json.Marshal(map[string]string{"approver": *as, "comment": *comment})
	var req approval.Request
	if err := adminDo(http.MethodPost, strings.TrimRight(*adminURL, "/")+"/approvals/"+url.PathEscape(id)+"/"+action, payload, &req); err != nil {
		return err
	}
	fmt.Printf("%s %s: %s by %s\n", req.ID, req.Tool, req.Status, req.Approver)
	return nil
}

func adminDo(method, u string, body []byte, out any) error {
	return adminCall(method, u, body, approval.CSRFHeader, out)
}

// adminCall sends a request to a gateway's admin API. Requests with a body
// carry the JSON content type and the given CSRF header.
func adminCall(method, u string, body []byte, csrfHeader string, out any) error {
	req, err := http.NewRequest(method, u, bytes.NewReader(body)) //nolint:gosec // operator-supplied admin URL
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(csrfHeader, "1")
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // operator-supplied admin URL
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, out)
}
