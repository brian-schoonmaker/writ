package gateway

import (
	"testing"
	"time"
)

func TestCallsRefillOverTime(t *testing.T) {
	l := limiter{Limits: Limits{CallsPerMinute: 60}}
	bot, now := caller{agent: "bot"}, time.Now()
	for i := range 60 {
		if wait, _ := l.allow(bot, now); wait != 0 {
			t.Fatalf("call %d has to wait %s", i+1, wait)
		}
	}
	// Refused calls don't add to the wait, and are logged once a minute.
	for i := range 100 {
		if wait, log := l.allow(bot, now); wait != time.Second || log != (i == 0) {
			t.Fatalf("refusal %d: wait %s, log %v", i+1, wait, log)
		}
	}
	now = now.Add(time.Second)
	if wait, _ := l.allow(bot, now); wait != 0 {
		t.Errorf("after a second: wait %s", wait)
	}
	if wait, _ := l.allow(bot, now); wait == 0 {
		t.Error("one second refilled more than one call")
	}

	// Callers who are back to a full allowance are forgotten.
	l.allow(caller{agent: "other"}, now.Add(2*time.Minute))
	if len(l.rates) != 1 {
		t.Errorf("%d callers remembered", len(l.rates))
	}
}

func TestPlacesAmongWaitingApprovals(t *testing.T) {
	l := limiter{Limits: Limits{WaitingApprovals: 2}}
	alice, bob, now := caller{"bot", "alice"}, caller{"bot", "bob"}, time.Now()
	first := l.startAsk(alice, now, time.Minute)
	if first == nil || l.startAsk(alice, now, time.Hour) == nil {
		t.Fatal("no place within the limit")
	}
	if l.startAsk(alice, now, time.Minute) != nil {
		t.Error("a third place")
	}
	if l.startAsk(bob, now, time.Minute) == nil {
		t.Error("alice's requests count against bob")
	}
	l.endAsk(alice, first)
	if l.startAsk(alice, now, time.Minute) == nil {
		t.Error("a decided request keeps its place")
	}
	if l.startAsk(alice, now.Add(59*time.Second), time.Minute) != nil {
		t.Error("a place came free early")
	}
	if l.startAsk(alice, now.Add(time.Minute), time.Minute) == nil {
		t.Error("an expired request keeps its place")
	}
	if len(l.asks) != 1 {
		t.Errorf("%d callers remembered", len(l.asks))
	}
}
