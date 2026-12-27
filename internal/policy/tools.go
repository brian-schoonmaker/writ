package policy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/open-policy-agent/opa/v1/sdk"
)

// ToolsPath is the Rego rule that decides which tools an agent is shown.
const ToolsPath = "/writ/tools/decision"

// ListInput is what a policy sees when an agent lists tools: a call's input
// before there is a call.
type ListInput struct {
	Upstream string      `json:"upstream"`
	Tools    []ToolInput `json:"tools"`
	Agent    *Agent      `json:"agent,omitempty"`
	Client   string      `json:"client"`
	Session  string      `json:"session"`
}

// HiddenTools returns the tools that would be denied whatever the arguments,
// each with the reasons. A bundle without the rule is an error.
func (o *OPA) HiddenTools(ctx context.Context, in ListInput) (map[string][]string, error) {
	res, err := o.opa.Decision(ctx, sdk.DecisionOptions{Now: time.Now(), Path: ToolsPath, Input: in})
	if err != nil {
		return nil, fmt.Errorf("evaluate tools policy: %w", err)
	}
	m, _ := res.Result.(map[string]any)
	hidden, ok := m["hidden"].(map[string]any)
	if !ok {
		return nil, errors.New("evaluate tools policy: no valid decision")
	}
	out := make(map[string][]string, len(hidden))
	for name, v := range hidden {
		out[name] = []string{}
		reasons, _ := v.([]any)
		for _, r := range reasons {
			if s, ok := r.(string); ok {
				out[name] = append(out[name], s)
			}
		}
	}
	return out, nil
}
