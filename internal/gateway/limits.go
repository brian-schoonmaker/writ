package gateway

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
)

// Limits says how much one caller may ask of the gateway. Zero is no limit.
type Limits struct {
	// CallsPerMinute is also how many calls may come at once.
	CallsPerMinute int
	// WaitingApprovals is how many of its calls may wait for a person.
	WaitingApprovals int
}

// Check reports limits that make no sense.
func (l Limits) Check() error {
	if l.CallsPerMinute < 0 || l.WaitingApprovals < 0 {
		return fmt.Errorf("limits can't be negative (0 is no limit)")
	}
	return nil
}

// SetLimits limits each caller. Call it before serving.
func (g *Gateway) SetLimits(l Limits) { g.limits.Limits = l }

// caller is who a limit applies to: an agent and the person it acts for,
// however many tokens and sessions it has. Callers without a token can't be
// told apart, so they share one.
type caller struct{ agent, onBehalfOf string }

func (c caller) String() string {
	switch {
	case c.agent == "":
		return "callers without a token"
	case c.onBehalfOf == "":
		return c.agent
	default:
		return c.agent + " for " + c.onBehalfOf
	}
}

// limiter counts what callers do. It is in memory, so each gateway process
// counts for itself.
type limiter struct {
	Limits
	mu    sync.Mutex
	rates map[caller]*callRate
	asks  map[caller][]*ask
}

type callRate struct {
	bucket *rate.Limiter
	logged time.Time // when a refusal was last logged
}

// ask is a call's place among those waiting for a person, until then.
type ask struct{ until time.Time }

// allow counts a call. If it's one too many, wait is how long until the caller
// may make another, and log is whether to say so: once a minute is enough.
func (l *limiter) allow(c caller, now time.Time) (wait time.Duration, log bool) {
	if l.CallsPerMinute == 0 {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.rates[c]
	if r == nil {
		// A full bucket is the same as none.
		for k, old := range l.rates {
			if old.bucket.TokensAt(now) >= float64(l.CallsPerMinute) {
				delete(l.rates, k)
			}
		}
		if l.rates == nil {
			l.rates = map[caller]*callRate{}
		}
		r = &callRate{bucket: rate.NewLimiter(rate.Limit(float64(l.CallsPerMinute)/60), l.CallsPerMinute)}
		l.rates[c] = r
	}
	res := r.bucket.ReserveN(now, 1)
	if wait = res.DelayFrom(now); wait == 0 {
		return 0, false
	}
	res.CancelAt(now) // refused calls don't push the next one back
	if log = now.Sub(r.logged) >= time.Minute; log {
		r.logged = now
	}
	return wait, log
}

// startAsk takes a place among c's calls waiting for a person, or returns nil
// if it has too many. The place is held until the request would expire, unless
// endAsk gives it back: otherwise an agent could ask, hang up, and ask again,
// and approvers would hear of each one.
func (l *limiter) startAsk(c caller, now time.Time, timeout time.Duration) *ask {
	a := &ask{until: now.Add(timeout)}
	if l.WaitingApprovals == 0 {
		return a
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, asks := range l.asks {
		if asks = slices.DeleteFunc(asks, func(a *ask) bool { return !now.Before(a.until) }); len(asks) == 0 {
			delete(l.asks, k)
		} else {
			l.asks[k] = asks
		}
	}
	if len(l.asks[c]) >= l.WaitingApprovals {
		return nil
	}
	if l.asks == nil {
		l.asks = map[caller][]*ask{}
	}
	l.asks[c] = append(l.asks[c], a)
	return a
}

func (l *limiter) endAsk(c caller, a *ask) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if asks := slices.DeleteFunc(l.asks[c], func(b *ask) bool { return a == b }); len(asks) > 0 {
		l.asks[c] = asks
	} else {
		delete(l.asks, c)
	}
}

// limitCalls refuses calls over the caller's limit. It runs inside the audit
// middleware, so refusals are recorded, and before anything is looked up.
func (g *Gateway) limitCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		var c caller
		if call.Extra != nil {
			if id, ok := identity.FromTokenInfo(call.Extra.TokenInfo); ok {
				c = caller{id.Agent, id.OnBehalfOf}
			}
		}
		wait, log := g.limits.allow(c, time.Now())
		if wait == 0 {
			return next(ctx, method, req)
		}
		if log {
			g.log.Warn("over the call limit; refusing calls", "caller", c.String(), "calls_per_minute", g.limits.CallsPerMinute)
		}
		if t, ok := g.tool(call.Params.Name); ok {
			audit.SetClass(ctx, string(t.Class))
		}
		reason := fmt.Sprintf("too many calls: the limit is %d a minute for %s", g.limits.CallsPerMinute, c)
		audit.SetOutcome(ctx, audit.Denied, reason)
		return toolError(fmt.Sprintf("writ: %s; try again in %ds", reason, int(math.Ceil(wait.Seconds())))), nil
	}
}
