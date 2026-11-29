package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
)

const auditUsage = `usage: writ audit tail [flags]

Print recent tool calls from a gateway's audit log, oldest first.

  writ audit tail -url http://localhost:9791          # via a gateway's admin API
  writ audit tail -db ./writ-audit.db -n 5            # read a local audit file
  writ audit tail -url http://localhost:9791 -f       # follow new calls

`

func auditCmd(args []string) error {
	if len(args) == 0 || args[0] != "tail" {
		fmt.Fprint(os.Stderr, auditUsage)
		return errors.New(`expected "writ audit tail"`)
	}
	fs := flag.NewFlagSet("audit tail", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, auditUsage); fs.PrintDefaults() }
	adminURL := fs.String("url", "", "gateway admin API base URL, e.g. http://localhost:9791")
	dbPath := fs.String("db", "", "audit SQLite file (alternative to -url)")
	n := fs.Int("n", 20, "number of recent events")
	follow := fs.Bool("f", false, "keep printing new events")
	interval := fs.Duration("interval", time.Second, "poll interval with -f")
	tool := fs.String("tool", "", "only this tool")
	outcome := fs.String("outcome", "", "only this outcome (ok, denied, tool_error, protocol_error, unavailable, unauthorized, started)")
	asJSON := fs.Bool("json", false, "print one JSON event per line")
	_ = fs.Parse(args[1:])

	var src eventSource
	switch {
	case *adminURL != "" && *dbPath != "":
		return errors.New("use either -url or -db, not both")
	case *adminURL != "":
		src = httpSource{base: strings.TrimRight(*adminURL, "/")}
	case *dbPath != "":
		if _, err := os.Stat(*dbPath); err != nil {
			return fmt.Errorf("audit db: %w", err)
		}
		db, err := audit.Open(*dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		src = db
	default:
		return errors.New("one of -url or -db is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	q := audit.Query{Limit: *n, Tool: *tool, Outcome: audit.Outcome(*outcome)}
	p := newPrinter(os.Stdout, *asJSON)
	for {
		events, err := src.List(ctx, q)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		p.print(events)
		if len(events) > 0 {
			q.AfterID = events[len(events)-1].ID
		}
		if !*follow {
			return nil
		}
		if q.AfterID == 0 {
			q.AfterID = -1 // nothing yet: keep following from the start (id > -1)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(*interval):
		}
	}
}

type eventSource interface {
	List(ctx context.Context, q audit.Query) ([]audit.Event, error)
}

type httpSource struct{ base string }

func (h httpSource) List(ctx context.Context, q audit.Query) ([]audit.Event, error) {
	v := url.Values{}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.AfterID > 0 {
		v.Set("after", strconv.FormatInt(q.AfterID, 10))
	}
	if q.Tool != "" {
		v.Set("tool", q.Tool)
	}
	if q.Outcome != "" {
		v.Set("outcome", string(q.Outcome))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.base+"/audit/events?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var body struct {
		Events []audit.Event `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode audit events: %w", err)
	}
	return body.Events, nil
}

type printer struct {
	w       io.Writer
	json    bool
	started bool
}

func newPrinter(w io.Writer, asJSON bool) *printer { return &printer{w: w, json: asJSON} }

func (p *printer) print(events []audit.Event) {
	if p.json {
		enc := json.NewEncoder(p.w)
		for _, ev := range events {
			_ = enc.Encode(ev)
		}
		return
	}
	tw := tabwriter.NewWriter(p.w, 0, 0, 2, ' ', 0)
	if !p.started {
		fmt.Fprintln(tw, "ID\tTIME\tUPSTREAM\tWHO\tSESSION\tTOOL\tOUTCOME\tCLASS\tMS\tDETAIL")
		p.started = true
	}
	for _, ev := range events {
		// DETAIL shows why a call failed or was denied, and its args otherwise.
		detail := string(ev.Args)
		if ev.Error != "" {
			detail = ev.Error
		}
		if ev.ApprovalID != "" && ev.Approver != "" && ev.Outcome != audit.Denied {
			detail = "approved by " + ev.Approver + " (" + ev.ApprovalID + "): " + detail
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			ev.ID, ev.Time.Local().Format("15:04:05.000"), ev.Upstream, who(ev.Agent, ev.OnBehalfOf, ev.Client),
			dash(short(ev.Session, 8)), ev.Tool, ev.Outcome, dash(ev.Class), ev.DurationMS, short(detail, 70))
	}
	_ = tw.Flush()
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// who names the caller: the verified agent (and principal) if there is one,
// else the client's self-reported name.
func who(agent, onBehalfOf, client string) string {
	switch {
	case agent != "" && onBehalfOf != "":
		return agent + " for " + onBehalfOf
	case agent != "":
		return agent
	default:
		return dash(client)
	}
}
