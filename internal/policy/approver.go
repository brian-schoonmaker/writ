package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/open-policy-agent/opa/v1/sdk"
)

// ApproverPath is the Rego rule that decides who may approve a call.
const ApproverPath = "/writ/approvals/decision"

// ApproverInput is what the approver policy sees.
type ApproverInput struct {
	Approver Approver        `json:"approver"`
	Request  ApprovalRequest `json:"request"`
}

// Approver is a signed-in person, from a verified OIDC ID token.
type Approver struct {
	Email  string `json:"email"`
	Name   string `json:"name,omitempty"`
	Issuer string `json:"issuer,omitempty"`
}

// ApprovalRequest describes the waiting call.
type ApprovalRequest struct {
	ID         string          `json:"id"`
	Upstream   string          `json:"upstream"`
	Tool       string          `json:"tool"`
	Class      string          `json:"class"`
	Agent      string          `json:"agent,omitempty"`
	OnBehalfOf string          `json:"on_behalf_of,omitempty"`
	Resources  json.RawMessage `json:"resources,omitempty"`
	Reasons    []string        `json:"reasons"`
}

// DecideApprover asks the bundle whether in.Approver may approve or deny
// in.Request. Callers must treat an error as "may not".
func (o *OPA) DecideApprover(ctx context.Context, in ApproverInput) (Decision, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: time.Now(), Path: ApproverPath, Input: in})
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate approver policy: %w", err)
	}
	return decisionFrom(res)
}

// decisionFrom reads {"allow": bool, "reasons": [string]}.
func decisionFrom(res *sdk.DecisionResult) (Decision, error) {
	d := Decision{ID: res.ID, Reasons: []string{}}
	for _, b := range res.Provenance.Bundles {
		d.Revision = b.Revision
	}
	m, ok := res.Result.(map[string]any)
	if !ok {
		return d, ErrNoDecision
	}
	if d.Allow, ok = m["allow"].(bool); !ok {
		return d, ErrNoDecision
	}
	reasons, _ := m["reasons"].([]any)
	for _, r := range reasons {
		if s, ok := r.(string); ok {
			d.Reasons = append(d.Reasons, s)
		}
	}
	return d, nil
}

// ViewerPath is the Rego rule that decides who may view a dashboard.
const ViewerPath = "/writ/dashboard/decision"

// DecideViewer asks the bundle whether in.Approver may view the dashboard
// for in.Request.Upstream. Callers must treat an error as "may not".
func (o *OPA) DecideViewer(ctx context.Context, in ApproverInput) (Decision, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: time.Now(), Path: ViewerPath, Input: in})
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate dashboard policy: %w", err)
	}
	return decisionFrom(res)
}
