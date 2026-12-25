# Who may view an upstream's dashboard and approval requests on the approvals
# site: the approvers listed for it (data.writ.approvers, see approvals.rego),
# with the same input shape:
#
#   {"approver": {"email": "bob@example.com", …}, "request": {"upstream": "render"}}
package writ.dashboard

import data.writ.approvals

default allowed := false

allowed if approvals.listed

decision := {"allow": true, "reasons": []} if {
	allowed
} else := {"allow": false, "reasons": [sprintf("%s is not an approver for %q, so can't view its dashboard or approval requests", [input.approver.email, input.request.upstream])]}
