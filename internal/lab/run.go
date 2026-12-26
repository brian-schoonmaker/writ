package lab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// Step statuses.
const (
	StatusPassed = "passed"
	StatusFailed = "failed" // an expectation didn't hold
	StatusError  = "error"  // the step couldn't run
)

// Result is one scenario run.
type Result struct {
	Scenario       string       `json:"scenario"`
	Setup          string       `json:"setup"`
	PolicyRevision string       `json:"policyRevision"`
	Passed         bool         `json:"passed"`
	Started        time.Time    `json:"started"`
	DurationMS     int64        `json:"durationMs"`
	Steps          []StepResult `json:"steps"`
	// Error is set when the run couldn't start (e.g. a bad setup), or was
	// stopped.
	Error string `json:"error,omitempty"`
	// Stopped: someone canceled the run, or it took too long.
	Stopped bool `json:"stopped,omitempty"`
}

// StepResult is what one step did and which expectations held.
type StepResult struct {
	Index      int     `json:"index"`
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	Status     string  `json:"status"`
	DurationMS int64   `json:"durationMs"`
	Checks     []Check `json:"checks,omitempty"`
	// Call is the tool call's result: for call steps, and for approve/deny
	// steps the call they decided (once it finished).
	Call *CallResult `json:"call,omitempty"`
	// Refused holds the approver policy's reasons when it refused the person.
	Refused []string      `json:"refused,omitempty"`
	Audit   *audit.Report `json:"audit,omitempty"`
	Error   string        `json:"error,omitempty"`
}

// Check is one expectation.
type Check struct {
	What string `json:"what"`
	Want string `json:"want"`
	Got  string `json:"got"`
	OK   bool   `json:"ok"`
}

// CallResult is one tool call as the agent and the audit log saw it.
type CallResult struct {
	Agent      string         `json:"agent,omitempty"`
	Tool       string         `json:"tool"`
	Args       map[string]any `json:"args,omitempty"`
	Outcome    string         `json:"outcome"`
	Decision   string         `json:"decision,omitempty"`
	Waiting    bool           `json:"waiting,omitempty"`
	Text       string         `json:"text,omitempty"`
	IsError    bool           `json:"isError,omitempty"`
	HTTPStatus int            `json:"httpStatus,omitempty"`
	ApprovalID string         `json:"approvalId,omitempty"`
	Approver   string         `json:"approver,omitempty"`
	// Event is the call's audit event (with its seq, trace ID, decision ID,
	// resolved resources, and policy revision).
	Event *audit.Event `json:"event,omitempty"`
	// Spans is the call's trace: the call, resolve, policy, approval,
	// upstream (when the run records spans).
	Spans      []Span `json:"spans,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// OutcomeRejected is the outcome when the gateway refused the agent's token before any call.
const OutcomeRejected = "rejected"

// Options configure a run.
type Options struct {
	Log *slog.Logger
	// Servers are the real MCP servers setups may use (nil: none).
	Servers *Servers
	// OnStep, if set, is called as each step finishes (for live views).
	OnStep func(StepResult)
	// Spans, if set, attaches each call's trace (see SpanRecorder).
	Spans *SpanRecorder
	// Human, if set, lets people decide human steps (the lab console);
	// OnHuman is called when a human step starts waiting.
	Human   *HumanInbox
	OnHuman func(HumanPrompt)
}

// Run starts a sandbox for setup, runs the scenario in it, and closes it.
// onStep, if set, is called as each step finishes (for live views).
func Run(ctx context.Context, setup *Setup, sc *Scenario, log *slog.Logger, onStep func(StepResult)) *Result {
	return RunWith(ctx, setup, sc, Options{Log: log, OnStep: onStep})
}

// RunWith is Run with options.
func RunWith(ctx context.Context, setup *Setup, sc *Scenario, opts Options) *Result {
	log, onStep := opts.Log, opts.OnStep
	res := &Result{Scenario: sc.Name, Setup: setup.Name, Started: time.Now(), Steps: []StepResult{}}
	defer func() { res.DurationMS = time.Since(res.Started).Milliseconds() }()
	if err := sc.Validate(); err != nil {
		res.Error = err.Error()
		return res
	}
	sb, err := Start(ctx, setup, opts.Servers, log)
	if ctx.Err() != nil {
		if err == nil {
			sb.Close()
		}
		res.Error, res.Stopped = stopped(ctx), true
		return res
	}
	if err != nil {
		res.Error = "start setup " + setup.Name + ": " + err.Error()
		return res
	}
	defer sb.Close()
	res.PolicyRevision = sb.PolicyRevision()

	r := &runner{sb: sb, calls: map[string]*pendingCall{}, spans: opts.Spans, inbox: opts.Human, onHuman: opts.OnHuman}
	defer r.cancelWaiting()
	res.Passed = true
	for i := range sc.Steps {
		st := &sc.Steps[i]
		start := time.Now()
		sr := StepResult{Index: i, Name: st.label(i), Kind: st.kind()}
		r.step(ctx, st, &sr)
		sr.DurationMS = time.Since(start).Milliseconds()
		if c := sr.Call; c != nil && c.Event != nil && c.Event.TraceID != "" && r.spans != nil {
			c.Spans = r.spans.Trace(c.Event.TraceID)
		}
		switch {
		case sr.Error != "":
			sr.Status = StatusError
		case failed(sr.Checks):
			sr.Status = StatusFailed
		default:
			sr.Status = StatusPassed
		}
		if sr.Status != StatusPassed {
			res.Passed = false
		}
		res.Steps = append(res.Steps, sr)
		if onStep != nil {
			onStep(sr)
		}
		if ctx.Err() != nil {
			res.Error, res.Stopped = stopped(ctx), true
			res.Passed = false
			break
		}
	}
	return res
}

// stopped says why a run ended before its scenario did.
func stopped(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "stopped: the run took too long"
	}
	return "stopped before it finished"
}

func failed(checks []Check) bool {
	for _, c := range checks {
		if !c.OK {
			return true
		}
	}
	return false
}

type runner struct {
	sb      *Sandbox
	spans   *SpanRecorder
	inbox   *HumanInbox
	onHuman func(HumanPrompt)
	calls   map[string]*pendingCall // waiting calls by step name
	order   []string                // waiting call step names, oldest first
}

// pendingCall is a call waiting for a human.
type pendingCall struct {
	step     string
	approval approval.Request
	expect   Expect
	done     chan *CallResult
	cancel   context.CancelFunc
}

func (r *runner) cancelWaiting() {
	for _, p := range r.calls {
		p.cancel()
	}
}

func (r *runner) step(ctx context.Context, st *Step, sr *StepResult) {
	switch {
	case st.Call != nil:
		r.call(ctx, st, sr)
	case st.Approve != nil:
		r.decide(ctx, st.Approve, true, st.Expect, sr)
	case st.Deny != nil:
		r.decide(ctx, st.Deny, false, st.Expect, sr)
	case st.Revoke != nil:
		a, ok := r.sb.agents[st.Revoke.Agent]
		if !ok {
			sr.Error = fmt.Sprintf("agent %q: %v", st.Revoke.Agent, errUnknownAgent)
			return
		}
		if _, err := r.sb.stack.Issuer.Revoke(ctx, a.id); err != nil {
			sr.Error = err.Error()
		}
	case st.VerifyAudit != nil:
		rep, err := r.sb.stack.Audit.Verify(ctx, audit.VerifyOptions{PublicKey: r.sb.stack.Audit.PublicKey()})
		if err != nil {
			sr.Error = err.Error()
			return
		}
		sr.Audit = &rep
		if e := st.Expect.AuditOK; e != nil {
			sr.Checks = append(sr.Checks, check("audit verifies", fmt.Sprint(*e), fmt.Sprint(rep.OK)))
		}
		if st.Expect.Problem != "" {
			var kinds []string
			for _, p := range rep.Problems {
				kinds = append(kinds, p.Kind)
			}
			got := strings.Join(kinds, ", ")
			sr.Checks = append(sr.Checks, Check{What: "audit problem", Want: st.Expect.Problem, Got: dash(got), OK: strings.Contains(","+strings.ReplaceAll(got, " ", "")+",", ","+st.Expect.Problem+",")})
		}
	case st.Tamper != nil:
		if err := r.tamper(ctx, st.Tamper); err != nil {
			sr.Error = err.Error()
		}
	case st.Wait != nil:
		select {
		case <-ctx.Done():
			sr.Error = stopped(ctx)
		case <-time.After(st.Wait.Duration):
		}
	case st.Human != nil:
		r.human(ctx, st, sr)
	}
}

// call makes one tool call as an agent. If policy makes it wait for a
// human, the step completes once the approval request exists, and a later
// approve or deny step finishes it.
func (r *runner) call(ctx context.Context, st *Step, sr *StepResult) {
	c := st.Call
	token := ""
	if c.Agent != "" {
		a, ok := r.sb.agents[c.Agent]
		if !ok {
			sr.Error = fmt.Sprintf("agent %q: %v", c.Agent, errUnknownAgent)
			return
		}
		token = a.token
	}

	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	sessions := make(chan string, 1)
	done := make(chan *CallResult, 1)
	go func() { done <- r.do(callCtx, token, c, sessions) }()

	var session string
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case cr := <-done:
			cancel()
			sr.Call = cr
			sr.Checks = callChecks(st.Expect, cr, false)
			return
		case session = <-sessions:
		case <-tick.C:
			if session == "" {
				continue
			}
			if req, ok := r.pendingFor(session); ok {
				name := st.Name
				if name == "" {
					name = fmt.Sprintf("#%d", sr.Index)
				}
				p := &pendingCall{step: name, approval: req, expect: st.Expect, done: done, cancel: cancel}
				r.calls[name] = p
				r.order = append(r.order, name)
				sr.Call = &CallResult{Agent: c.Agent, Tool: c.Tool, Args: c.Args, Outcome: "waiting", Decision: "approve", Waiting: true, ApprovalID: req.ID}
				sr.Checks = callChecks(st.Expect, sr.Call, true)
				if st.Expect.wantsOutcome() {
					// It expects how the call ends (e.g. a timeout
					// scenario): keep waiting, and check it when it finishes.
					delete(r.calls, name)
					r.order = r.order[:len(r.order)-1]
					select {
					case cr := <-done:
						sr.Call = cr
						sr.Checks = callChecks(st.Expect, cr, false)
					case <-ctx.Done():
						sr.Error = stopped(ctx)
					}
					cancel()
				}
				return
			}
		case <-ctx.Done():
			cancel()
			sr.Error = stopped(ctx)
			return
		}
	}
}

func (r *runner) pendingFor(session string) (approval.Request, bool) {
	for _, req := range r.sb.approvals.List(approval.Pending) {
		if req.Session == session {
			return req, true
		}
	}
	return approval.Request{}, false
}

// do makes the call over MCP, like an agent: its own session, its token as
// a bearer token. It reports the session ID as soon as it has one.
func (r *runner) do(ctx context.Context, token string, c *CallAction, sessions chan<- string) *CallResult {
	start := time.Now()
	cr := &CallResult{Agent: c.Agent, Tool: c.Tool, Args: c.Args}
	defer func() { cr.DurationMS = time.Since(start).Milliseconds() }()

	status := &statusRecorder{}
	transport := &mcp.StreamableClientTransport{
		Endpoint:             r.sb.URL,
		HTTPClient:           &http.Client{Transport: &bearerTransport{token: token, status: status}},
		DisableStandaloneSSE: true,
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "writ-lab", Version: "1"}, nil).Connect(ctx, transport, nil)
	if err != nil {
		if code := status.rejected(); code != 0 {
			cr.Outcome, cr.HTTPStatus, cr.Text = OutcomeRejected, code, "the gateway refused the token ("+http.StatusText(code)+")"
		} else {
			cr.Outcome, cr.Text = "error", err.Error()
		}
		return cr
	}
	defer func() { _ = cs.Close() }()
	sessions <- cs.ID()

	args := c.Args
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: c.Tool, Arguments: args})
	switch {
	case err != nil && status.rejected() != 0:
		cr.Outcome, cr.HTTPStatus, cr.Text = OutcomeRejected, status.rejected(), err.Error()
		return cr
	case err != nil:
		cr.Text = err.Error()
	default:
		cr.IsError = res.IsError
		for _, ct := range res.Content {
			if t, ok := ct.(*mcp.TextContent); ok {
				cr.Text = truncate(t.Text, 4000)
				break
			}
		}
	}

	// The audit event for this session is the call's record.
	if ev := r.eventFor(context.WithoutCancel(ctx), cs.ID()); ev != nil {
		cr.Event = ev
		cr.Outcome = string(ev.Outcome)
		cr.ApprovalID, cr.Approver = ev.ApprovalID, ev.Approver
		switch {
		case ev.ApprovalID != "":
			cr.Decision = "approve"
		case ev.Outcome == audit.Denied:
			cr.Decision = "deny"
		case ev.Outcome == audit.ProtocolError && ev.Class == "":
			// Unknown tool: never reached policy.
		default:
			cr.Decision = "allow"
		}
	} else if cr.Outcome == "" {
		cr.Outcome = "error"
	}
	return cr
}

func (r *runner) eventFor(ctx context.Context, session string) *audit.Event {
	evs, err := r.sb.stack.Audit.List(ctx, audit.Query{Limit: 200})
	if err != nil {
		return nil
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Session == session {
			ev := evs[i]
			return &ev
		}
	}
	return nil
}

// decide approves or denies a waiting call as a person, if the approver
// policy lets them, then waits for the call to finish.
func (r *runner) decide(ctx context.Context, d *DecideAction, approve bool, exp Expect, sr *StepResult) {
	name, p, errText := r.waiting(d.Step)
	if p == nil {
		sr.Error = errText
		return
	}
	reasons := r.refusal(ctx, p.approval, d.By)
	refused := len(reasons) > 0
	if refused {
		sr.Refused = reasons
	}
	if exp.Refused != nil {
		sr.Checks = append(sr.Checks, check("approver refused", fmt.Sprint(*exp.Refused), fmt.Sprint(refused)))
	}
	if exp.RefusedContains != "" {
		got := strings.Join(sr.Refused, "; ")
		sr.Checks = append(sr.Checks, Check{What: "refusal says", Want: exp.RefusedContains, Got: dash(got), OK: strings.Contains(got, exp.RefusedContains)})
	}
	if refused {
		if exp.Refused == nil {
			sr.Checks = append(sr.Checks, Check{What: "approver may decide", Want: "true", Got: "refused: " + strings.Join(sr.Refused, "; ")})
		}
		return // the call keeps waiting
	}
	r.resolve(ctx, name, p, approve, d.By, d.Comment, exp, sr)
}

// waiting finds the waiting call a decision is for: the named step, or the
// latest waiting call.
func (r *runner) waiting(step string) (string, *pendingCall, string) {
	name := step
	if name == "" && len(r.order) > 0 {
		name = r.order[len(r.order)-1]
	}
	p, ok := r.calls[name]
	if !ok {
		if step != "" {
			return "", nil, fmt.Sprintf("step %q isn't waiting for approval", step)
		}
		return "", nil, "no call is waiting for approval"
	}
	return name, p, ""
}

// refusal asks the approver policy whether by may decide req, returning its
// reasons if not (nil if they may).
func (r *runner) refusal(ctx context.Context, req approval.Request, by string) []string {
	reasons, err := approval.Refusal(ctx, r.sb.stack.Policy, policy.Approver{Email: strings.ToLower(by)}, req)
	if err != nil {
		return []string{reasons[0] + ": " + err.Error()}
	}
	return reasons
}

// resolve records the decision and waits for the call to finish, checking
// the step's expectations against how it ended.
func (r *runner) resolve(ctx context.Context, name string, p *pendingCall, approve bool, by, comment string, exp Expect, sr *StepResult) {
	if _, err := r.sb.approvals.ResolveVia(p.approval.ID, approve, strings.ToLower(by), comment, approval.ViaLab); err != nil {
		sr.Error = err.Error()
		return
	}
	r.forget(name)
	select {
	case cr := <-p.done:
		p.cancel()
		sr.Call = cr
		sr.Checks = append(sr.Checks, callChecks(exp, cr, false)...)
	case <-time.After(30 * time.Second):
		p.cancel()
		sr.Error = "the call didn't finish within 30s of the decision"
	case <-ctx.Done():
		p.cancel()
		sr.Error = stopped(ctx)
	}
}

// forget drops a call that no longer waits.
func (r *runner) forget(name string) {
	delete(r.calls, name)
	r.order = slices.DeleteFunc(r.order, func(n string) bool { return n == name })
}

// human waits for a person in the console to decide the waiting call. A
// person the approver policy refuses is told why, and the step keeps
// waiting for someone who may decide.
func (r *runner) human(ctx context.Context, st *Step, sr *StepResult) {
	h := st.Human
	name, p, errText := r.waiting(h.Step)
	if p == nil && h.IfWaiting {
		return
	}
	if r.inbox == nil {
		sr.Error = "a person must decide this step: run the scenario in the lab console (writ lab)"
		return
	}
	if p == nil {
		sr.Error = errText
		return
	}
	timeout := 10 * time.Minute
	if h.Timeout.Duration > 0 {
		timeout = h.Timeout.Duration
	}
	prompt := HumanPrompt{Step: sr.Index, Name: sr.Name, Prompt: h.Prompt, Call: name, Approval: p.approval, Expires: time.Now().Add(timeout)}
	r.inbox.open(prompt)
	defer r.inbox.close()
	if r.onHuman != nil {
		r.onHuman(prompt)
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case d := <-r.inbox.decisions:
			if reasons := r.refusal(ctx, p.approval, d.By); len(reasons) > 0 {
				sr.Refused = append(sr.Refused, reasons...)
				d.reply <- DecisionReply{Refused: reasons}
				continue
			}
			d.reply <- DecisionReply{Accepted: true}
			r.inbox.close()
			r.resolve(ctx, name, p, d.Approve, d.By, d.Comment, st.Expect, sr)
			return
		case cr := <-p.done:
			// The approval ran out (or the call failed) before anyone decided.
			p.cancel()
			r.forget(name)
			sr.Call = cr
			sr.Checks = append(sr.Checks, callChecks(st.Expect, cr, false)...)
			if !st.Expect.wantsOutcome() {
				sr.Error = "nobody decided before the approval timed out"
			}
			return
		case <-deadline.C:
			sr.Error = fmt.Sprintf("nobody decided within %s", timeout)
			return
		case <-ctx.Done():
			sr.Error = stopped(ctx)
			return
		}
	}
}

// tamper edits the audit file directly, as someone with access to it could.
func (r *runner) tamper(ctx context.Context, t *TamperAction) error {
	db, err := sql.Open("sqlite", "file:"+r.sb.auditPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var res sql.Result
	if t.Delete {
		res, err = db.ExecContext(ctx, `DELETE FROM events WHERE seq = ?`, t.Seq)
	} else {
		sets, args := []string{}, []any{}
		for col, v := range t.Set {
			if !tamperable[col] { // validated already; columns are never interpolated unchecked
				return fmt.Errorf("unknown column %q", col)
			}
			sets = append(sets, col+" = ?")
			args = append(args, v)
		}
		args = append(args, t.Seq)
		res, err = db.ExecContext(ctx, `UPDATE events SET `+strings.Join(sets, ", ")+` WHERE seq = ?`, args...) //nolint:gosec // columns from a fixed allowlist
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("no sealed audit event with seq %d", t.Seq)
	}
	return nil
}

// callChecks compares a call's result with the expectations. While the
// call waits, only the decision and waiting are known.
func callChecks(e Expect, cr *CallResult, waiting bool) []Check {
	var cs []Check
	if e.Waits != nil {
		cs = append(cs, check("waits for approval", fmt.Sprint(*e.Waits), fmt.Sprint(waiting)))
	}
	if e.Decision != "" {
		cs = append(cs, check("policy decision", e.Decision, cr.Decision))
	}
	if waiting {
		return cs
	}
	if e.Outcome != "" {
		cs = append(cs, check("outcome", e.Outcome, cr.Outcome))
	}
	if e.TextContains != "" {
		cs = append(cs, Check{What: "text contains", Want: e.TextContains, Got: truncate(dash(cr.Text), 200), OK: strings.Contains(cr.Text, e.TextContains)})
	}
	if e.Approver != "" {
		cs = append(cs, check("approver", e.Approver, cr.Approver))
	}
	return cs
}

func check(what, want, got string) Check {
	return Check{What: what, Want: want, Got: dash(got), OK: want == got}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// bearerTransport sends the agent's token and remembers a refusal.
type bearerTransport struct {
	token  string
	status *statusRecorder
}

func (b *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if b.token != "" {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		b.status.set(resp.StatusCode)
	}
	return resp, err
}

type statusRecorder struct{ code int }

func (s *statusRecorder) set(c int)     { s.code = c }
func (s *statusRecorder) rejected() int { return s.code }

// MarshalIndent is a helper for printing results.
func (r *Result) MarshalIndent() []byte {
	b, _ := json.MarshalIndent(r, "", "  ")
	return b
}

// wantsOutcome reports whether a call step's expectations are about how the
// call ends, so a call that waits for a human must be waited out. Otherwise
// the step completes as soon as the call is waiting, and a later approve or
// deny step (or nobody) finishes it.
func (e Expect) wantsOutcome() bool {
	if e.Waits != nil {
		return !*e.Waits
	}
	return e.Outcome != "" || e.TextContains != "" || e.Approver != ""
}
