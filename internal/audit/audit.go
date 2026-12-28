// Package audit records every tool call an agent makes through Writ.
//
// The gateway writes an event before forwarding a call and completes it
// afterwards. If the event can't be written, the call is not forwarded:
// nothing reaches an upstream without a record. Arguments are redacted before
// they are stored, and results are never stored, only their outcome.
package audit

import (
	"context"
	"encoding/json"
	"time"
)

// Outcome is how a tool call ended.
type Outcome string

// Outcomes, from the agent's point of view.
const (
	// Started means the call was recorded and forwarded but has not finished
	// (or the gateway stopped before it did).
	Started Outcome = "started"
	// OK means the upstream returned a successful result.
	OK Outcome = "ok"
	// ToolError means the upstream ran the tool and reported an error.
	ToolError Outcome = "tool_error"
	// ProtocolError means the call was invalid, e.g. an unknown tool.
	ProtocolError Outcome = "protocol_error"
	// Unavailable means the gateway could not reach the upstream.
	Unavailable Outcome = "unavailable"
	// Unauthorized means the upstream rejected the gateway's credentials.
	Unauthorized Outcome = "unauthorized"
	// Denied means policy refused the call; it never reached the upstream.
	Denied Outcome = "denied"
	// Unverified means the record isn't the gateway's: someone else added or
	// changed it before it was sealed.
	Unverified Outcome = "unverified"
)

// Event is one tool call.
type Event struct {
	ID       int64     `json:"id"`
	Time     time.Time `json:"time"`
	Upstream string    `json:"upstream"`
	Session  string    `json:"session"`
	Client   string    `json:"client"`
	// Agent, OnBehalfOf, and TokenID come from a verified Writ token; empty
	// for anonymous calls.
	Agent      string          `json:"agent,omitempty"`
	OnBehalfOf string          `json:"onBehalfOf,omitempty"`
	TokenID    string          `json:"tokenId,omitempty"`
	Tool       string          `json:"tool"`
	Class      string          `json:"class,omitempty"`
	Args       json.RawMessage `json:"args"`
	// Resources are the resolved targets the policy considered.
	Resources  json.RawMessage `json:"resources,omitempty"`
	Outcome    Outcome         `json:"outcome"`
	Error      string          `json:"error,omitempty"`
	DurationMS int64           `json:"durationMs"`
	// DecisionID and PolicyRevision identify the policy decision and the
	// bundle that made it, matching OPA's decision logs.
	DecisionID     string `json:"decisionId,omitempty"`
	PolicyRevision string `json:"policyRevision,omitempty"`
	// ApprovalID and Approver are set when policy required human approval.
	ApprovalID string `json:"approvalId,omitempty"`
	Approver   string `json:"approver,omitempty"`
	// TraceID links the event to its OpenTelemetry trace.
	TraceID string `json:"traceId,omitempty"`
	// Seq is the event's place in the hash chain (0 until it is sealed).
	Seq int64 `json:"seq,omitempty"`
}

// Query selects events.
type Query struct {
	// AfterID returns events with a larger ID, oldest first (for following).
	// When zero, and Since too, the most recent Limit events are returned, oldest first; use
	// a negative AfterID to read from the very first event (see Each).
	AfterID int64
	// Since leaves out earlier events, and starts from the oldest of the rest.
	Since time.Time
	// Limit caps the number of events (default 50, max 1000).
	Limit int
	// Tool and Outcome filter when non-empty.
	Tool    string
	Outcome Outcome
}

// Log stores events.
type Log interface {
	// Begin records a new event and sets its ID. It must succeed before a call
	// is forwarded.
	Begin(ctx context.Context, ev *Event) error
	// Finish records the event's outcome, error, and duration.
	Finish(ctx context.Context, ev *Event) error
	// List returns events matching q.
	List(ctx context.Context, q Query) ([]Event, error)
	Close() error
}

type ctxKey struct{}

// WithEvent attaches the in-flight event to ctx, so code handling the call
// can refine its outcome (e.g. Unavailable).
func WithEvent(ctx context.Context, ev *Event) context.Context {
	return context.WithValue(ctx, ctxKey{}, ev)
}

// FromContext returns the in-flight event, or nil if the call isn't audited.
func FromContext(ctx context.Context) *Event {
	ev, _ := ctx.Value(ctxKey{}).(*Event)
	return ev
}

// SetOutcome refines the outcome of the call in ctx, if it is audited.
func SetOutcome(ctx context.Context, o Outcome, errText string) {
	if ev := FromContext(ctx); ev != nil {
		ev.Outcome = o
		ev.Error = truncate(errText, maxErrorLen)
	}
}

// SetClass records the tool's class for the call in ctx.
func SetClass(ctx context.Context, class string) {
	if ev := FromContext(ctx); ev != nil {
		ev.Class = class
	}
}

// SetResources records the resources the policy considered for the call in ctx.
func SetResources(ctx context.Context, resources json.RawMessage) {
	if ev := FromContext(ctx); ev != nil {
		ev.Resources = resources
	}
}

// SetApproval records the approval request (and, once known, who resolved
// it) for the call in ctx.
func SetApproval(ctx context.Context, id, approver string) {
	if ev := FromContext(ctx); ev != nil {
		ev.ApprovalID, ev.Approver = id, approver
	}
}

// SetDecision records which policy decision covered the call in ctx.
func SetDecision(ctx context.Context, id, revision string) {
	if ev := FromContext(ctx); ev != nil {
		ev.DecisionID, ev.PolicyRevision = id, revision
	}
}

const (
	maxErrorLen = 300
	// maxNameLen is for names a caller makes up: its own, and the tool's.
	maxNameLen = 200
)

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
