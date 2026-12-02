package policy

import (
	"context"
	"fmt"
	"time"

	"github.com/open-policy-agent/opa/v1/sdk"
)

// LabPath is the Rego rule that decides who may use the scenario lab.
const LabPath = "/writ/lab/decision"

// Lab actions.
const (
	LabView   = "view"
	LabEdit   = "edit"
	LabRun    = "run"
	LabDecide = "decide"
)

// LabActions are every lab action, for reporting what someone may do.
var LabActions = []string{LabView, LabEdit, LabRun, LabDecide}

// LabInput is what the lab policy sees.
type LabInput struct {
	User   Approver `json:"user"`
	Action string   `json:"action"`
}

// DecideLab asks the bundle whether in.User may take in.Action in the lab.
// Callers must treat an error as "may not".
func (o *OPA) DecideLab(ctx context.Context, in LabInput) (Decision, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: time.Now(), Path: LabPath, Input: in})
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate lab policy: %w", err)
	}
	return decisionFrom(res)
}
