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
)

// Limits says how much one caller may ask of the gateway. Zero is no limit.
type Limits struct {
	// CallsPerMinute is also how many calls may come at once.
	CallsPerMinute int
	// WaitingApprovals is how many of its calls may wait for a person.
	WaitingApprovals int
}

// minSessions is the least a caller may start a minute, for agents that start
// one for every call.
const minSessions = 300

// sessionsPerMinute is how many sessions a caller may start. Each takes memory
// until it's closed, so a limit on calls comes with one on sessions.
func (l Limits) sessionsPerMinute() int {
	if l.CallsPerMinute == 0 {
		return 0
	}
	return max(l.CallsPerMinute, minSessions)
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
	mu       sync.Mutex
	calls    map[caller]*callRate
	sessions map[caller]*callRate
	asks     map[caller][]*ask
}

type callRate struct {
	bucket *rate.Limiter
	told   time.Time // when a refusal was last recorded
	untold int       // refusals since then
}

// refusal is what allow says about a call.
type refusal struct {
	wait time.Duration // until the caller may try again; 0 if the call is allowed
	// record is whether to put this refusal in the audit log and the gateway's.
	// One a minute is enough: a caller over its limit could otherwise fill the
	// disk. untold is how many went unrecorded since the last.
	record bool
	untold int
}

// ask is a call's place among those waiting for a person, until then.
type ask struct{ until time.Time }

func (l *limiter) allowCall(c caller, now time.Time) refusal {
	return l.allow(&l.calls, l.CallsPerMinute, c, now)
}

func (l *limiter) allowSession(c caller, now time.Time) refusal {
	return l.allow(&l.sessions, l.sessionsPerMinute(), c, now)
}

// allow counts one more for c in rates.
func (l *limiter) allow(rates *map[caller]*callRate, perMinute int, c caller, now time.Time) refusal {
	if perMinute == 0 {
		return refusal{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	r := (*rates)[c]
	if r == nil {
		// A full bucket is the same as none, unless there's something to tell.
		for k, old := range *rates {
			if old.untold == 0 && old.bucket.TokensAt(now) >= float64(perMinute) {
				delete(*rates, k)
			}
		}
		if *rates == nil {
			*rates = map[caller]*callRate{}
		}
		r = &callRate{bucket: rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)}
		(*rates)[c] = r
	}
	res := r.bucket.ReserveN(now, 1)
	wait := res.DelayFrom(now)
	if wait == 0 {
		return refusal{}
	}
	res.CancelAt(now) // refused calls don't push the next one back
	if now.Sub(r.told) < time.Minute {
		r.untold++
		return refusal{wait: wait}
	}
	out := refusal{wait: wait, record: true, untold: r.untold}
	r.told, r.untold = now, 0
	return out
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

type refusalKey struct{}

// checkLimit counts a call once, however many middlewares ask.
func (g *Gateway) checkLimit(ctx context.Context, extra *mcp.RequestExtra) (context.Context, refusal) {
	if r, ok := ctx.Value(refusalKey{}).(refusal); ok {
		return ctx, r
	}
	r := g.limits.allowCall(callerFrom(extra), time.Now())
	return context.WithValue(ctx, refusalKey{}, r), r
}

func callerFrom(extra *mcp.RequestExtra) caller {
	if a := agentFrom(extra); a != nil {
		return caller{a.ID, a.OnBehalfOf}
	}
	return caller{}
}

// recordCalls puts calls in the audit log, except for refusals that
// limitCalls is going to count instead.
func (g *Gateway) recordCalls(record mcp.Middleware) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		recorded := record(next)
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && call.Params != nil {
				var r refusal
				if ctx, r = g.checkLimit(ctx, call.Extra); r.wait > 0 && !r.record {
					return next(ctx, method, req)
				}
			}
			return recorded(ctx, method, req)
		}
	}
}

// limitCalls refuses calls and sessions over the caller's limit. It runs
// inside the audit middleware, so refusals can be recorded, and before
// anything is looked up.
func (g *Gateway) limitCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if start, ok := req.(*mcp.ServerRequest[*mcp.InitializeParams]); ok {
			c := callerFrom(start.Extra)
			r := g.limits.allowSession(c, time.Now())
			if r.wait == 0 {
				return next(ctx, method, req)
			}
			if r.record {
				g.log.Warn("over the limit; refusing new sessions", "caller", c.String(), "sessions_per_minute", g.limits.sessionsPerMinute())
			}
			return nil, fmt.Errorf("writ: too many new sessions: the limit is %d a minute for %s; %s", g.limits.sessionsPerMinute(), c, tryAgain(r.wait))
		}
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		ctx, r := g.checkLimit(ctx, call.Extra)
		if r.wait == 0 {
			return next(ctx, method, req)
		}
		c := callerFrom(call.Extra)
		if r.record {
			g.log.Warn("over the call limit; refusing calls", "caller", c.String(), "calls_per_minute", g.limits.CallsPerMinute, "refused_since_last_warning", r.untold)
		}
		if t, ok := g.tool(call.Params.Name); ok {
			audit.SetClass(ctx, string(t.Class))
		}
		reason := fmt.Sprintf("too many calls: the limit is %d a minute for %s", g.limits.CallsPerMinute, c)
		recorded := reason
		if r.untold > 0 {
			recorded = fmt.Sprintf("%s (%d more refused since the last one recorded)", reason, r.untold)
		}
		audit.SetOutcome(ctx, audit.Denied, recorded)
		return toolError("writ: " + reason + "; " + tryAgain(r.wait)), nil
	}
}

func tryAgain(wait time.Duration) string {
	return fmt.Sprintf("try again in %ds", int(math.Ceil(wait.Seconds())))
}
