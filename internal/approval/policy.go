package approval

import (
	"context"

	"github.com/brian-schoonmaker/writ/internal/policy"
)

// ApproverPolicy decides who may approve or deny a request (*policy.OPA).
type ApproverPolicy interface {
	DecideApprover(ctx context.Context, in policy.ApproverInput) (policy.Decision, error)
}

// Refusal asks policy whether who may decide r. It returns nil if they may,
// or the reasons they may not. A policy that can't be evaluated refuses, and
// its error is returned for the log.
func Refusal(ctx context.Context, p ApproverPolicy, who policy.Approver, r Request) ([]string, error) {
	d, err := p.DecideApprover(ctx, policy.ApproverInput{
		Approver: who,
		Request: policy.ApprovalRequest{
			ID: r.ID, Upstream: r.Upstream, Tool: r.Tool, Class: r.Class,
			Agent: r.Agent, OnBehalfOf: r.OnBehalfOf, Resources: r.Resources, Reasons: r.Reasons,
		},
	})
	switch {
	case err != nil:
		return []string{"the approver policy could not be evaluated"}, err
	case d.Allow:
		return nil, nil
	case len(d.Reasons) == 0:
		return []string{"policy gave no reason"}, nil
	}
	return d.Reasons, nil
}
