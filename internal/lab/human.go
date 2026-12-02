package lab

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
)

// HumanPrompt is a human step waiting for a person: what they're deciding.
type HumanPrompt struct {
	// Step is the human step's index; Name its label.
	Step   int    `json:"step"`
	Name   string `json:"name"`
	Prompt string `json:"prompt,omitempty"`
	// Call names the waiting call step, and Approval is its request: the
	// tool, agent, on whose behalf, resolved targets, and why it needs a
	// human.
	Call     string           `json:"call"`
	Approval approval.Request `json:"approval"`
	Expires  time.Time        `json:"expires"`
}

// Decision is a person's answer to a human step.
type Decision struct {
	Approve bool   `json:"approve"`
	By      string `json:"by"`
	Comment string `json:"comment,omitempty"`
}

// DecisionReply says whether a decision was taken. Refused holds the
// approver policy's reasons when the person may not decide; the step keeps
// waiting for someone who may.
type DecisionReply struct {
	Accepted bool     `json:"accepted"`
	Refused  []string `json:"refused,omitempty"`
}

// ErrNothingToDecide means no human step is waiting.
var ErrNothingToDecide = errors.New("nothing is waiting for a person")

// HumanInbox connects a run's human steps to the people deciding them. One
// per run.
type HumanInbox struct {
	mu        sync.Mutex
	prompt    *HumanPrompt
	decisions chan humanDecision
}

type humanDecision struct {
	Decision
	reply chan DecisionReply
}

// NewHumanInbox returns an inbox for one run.
func NewHumanInbox() *HumanInbox {
	return &HumanInbox{decisions: make(chan humanDecision)}
}

// Pending returns what's waiting for a person, if anything.
func (h *HumanInbox) Pending() *HumanPrompt {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prompt == nil {
		return nil
	}
	p := *h.prompt
	return &p
}

// Decide hands a person's decision to the waiting step and returns whether
// it was taken.
func (h *HumanInbox) Decide(ctx context.Context, d Decision) (DecisionReply, error) {
	if d.By == "" {
		return DecisionReply{}, errors.New("by (who is deciding) is required")
	}
	if h.Pending() == nil {
		return DecisionReply{}, ErrNothingToDecide
	}
	hd := humanDecision{Decision: d, reply: make(chan DecisionReply, 1)}
	select {
	case h.decisions <- hd:
	case <-ctx.Done():
		return DecisionReply{}, ctx.Err()
	case <-time.After(5 * time.Second):
		return DecisionReply{}, ErrNothingToDecide // the step stopped waiting meanwhile
	}
	select {
	case r := <-hd.reply:
		return r, nil
	case <-ctx.Done():
		return DecisionReply{}, ctx.Err()
	}
}

func (h *HumanInbox) open(p HumanPrompt) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prompt = &p
}

func (h *HumanInbox) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.prompt = nil
}
