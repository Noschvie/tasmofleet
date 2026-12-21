package web

import (
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// cooldownEnv is the rule pages' environment with the page clock stopped at now and a finished live check that held
// the kitchen back until until.
func cooldownEnv(t *testing.T, now, until time.Time) (*env, *rulesMem, *rulePolicy, *fakeCheck) {
	t.Helper()
	rp := defaultRP()
	fc := &fakeCheck{start: LiveNothing, st: LiveCheck{Held: map[model.DeviceID]time.Time{1: until}}}
	e, mem, _ := rulesEnvDeps(t, func(d *Deps) { d.Policy, d.PolicyCheck = rp, fc; d.Clock = noonClock{now} })
	return e, mem, rp, fc
}

// Why: a Run now that read nothing for a device looks like a broken check ("Not judged" stays). Every tab Run now
// is drawn on says which device was left alone and from when it can be read again, as a day-relative time that
// is not mistaken for today when it is not (#422, #989).
func TestRunNowNamesTheDevicesTheCooldownHeldBack(t *testing.T) {
	cases := []struct {
		name string
		now  time.Time
		page string
	}{
		{"overview", time.Date(2026, 11, 19, 14, 0, 0, 0, time.Local), "/policy"},
		{"deviations", time.Date(2026, 11, 19, 14, 0, 0, 0, time.Local), "/policy/deviations"},
		{"across midnight", time.Date(2026, 11, 19, 23, 58, 0, 0, time.Local), "/policy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			until := c.now.Add(3 * time.Minute)
			e, mem, _, _ := cooldownEnv(t, c.now, until)
			ruleSeed(t, e, mem, nil)
			r, body := e.do(t, "GET", c.page+"?ok=checked", "admin", nil)
			if r.StatusCode != 200 {
				t.Fatalf("status %d", r.StatusCode)
			}
			note := between(body, `data-cooldown`, "</div>")
			if !strings.Contains(note, "Read less than 5 minutes ago, not read again:") || !strings.Contains(note, "kitchen") {
				t.Errorf("the note names the cooldown and the device:\n%q", note)
			}
			want := ui.StampRelativeText(c.now, until)
			if c.name == "across midnight" && strings.HasPrefix(want, "Today") {
				t.Fatalf("a time on the next day must carry its date: %q", want)
			}
			if !strings.Contains(note, `data-ts="relative"`) || !strings.Contains(note, ">"+want+"</time>") {
				t.Errorf("the time %q is a day stamp:\n%q", want, note)
			}
		})
	}
}

// Why: the note belongs to the result of a check. Without a hold, on a page that shows no result, and once the devices
// can be read again (an old link), the page must not claim one.
func TestTheCooldownNoteIsOnlyOnAResultWhileItHolds(t *testing.T) {
	now := time.Date(2026, 11, 19, 14, 0, 0, 0, time.Local)
	for _, c := range []struct {
		name, page string
		until      time.Time
		held       bool
	}{
		{"nothing held", "/policy?ok=checked", now.Add(3 * time.Minute), false},
		{"no result", "/policy", now.Add(3 * time.Minute), true},
		{"over", "/policy?ok=checked", now.Add(-time.Minute), true},
	} {
		e, mem, _, fc := cooldownEnv(t, now, c.until)
		if !c.held {
			fc.st.Held = nil
		}
		ruleSeed(t, e, mem, nil)
		if _, body := e.do(t, "GET", c.page, "admin", nil); strings.Contains(body, "not read again") {
			t.Errorf("%s: the page claims a hold", c.name)
		}
	}
}

// Why: a Check now that skipped a device looks like it did nothing. The reason is shown for the devices this rule
// judges only: the hold of an unrelated device says nothing about this rule's result.
func TestRuleCheckNowSaysUntilWhenTheCooldownHeldItsDevices(t *testing.T) {
	now := time.Date(2026, 11, 19, 14, 0, 0, 0, time.Local)
	e, mem, rp, _ := cooldownEnv(t, now, now.Add(3*time.Minute))
	id := ruleSeed(t, e, mem, nil)
	rp.judged = []policy.Outcome{{DeviceID: 1, RuleID: id, Kind: policy.OutcomeUnknown}}
	_, body := e.do(t, "GET", "/policy/rules/"+id+"?ok=checked", "admin", nil)
	note := between(body, `data-cooldown`, "</div>")
	if !strings.Contains(note, "read less than 5 minutes ago were not read again") || !strings.Contains(note, ">Today 14:03</time>") {
		t.Errorf("the page says why and until when:\n%q", note)
	}
	for _, other := range []policy.Outcome{{DeviceID: 2, RuleID: id, Kind: policy.OutcomeUnknown}, {DeviceID: 1, RuleID: id, Kind: policy.OutcomeExcepted}} {
		rp.judged = []policy.Outcome{other} // kitchen is held, but this rule does not judge it
		if _, body = e.do(t, "GET", "/policy/rules/"+id+"?ok=checked", "admin", nil); strings.Contains(body, "data-cooldown") {
			t.Errorf("a hold of a device this rule does not judge is no news for it: %+v", other)
		}
	}
}

// Why: when the whole fleet is held back the note must stay a note; it names the first few devices and counts
// the rest instead of listing a fleet.
func TestRunNowNamesAtMostFiveHeldDevices(t *testing.T) {
	now := time.Date(2026, 11, 19, 14, 0, 0, 0, time.Local)
	e, mem, rp, fc := cooldownEnv(t, now, now.Add(3*time.Minute))
	rp.more = 5 // eight devices in all
	for _, d := range rp.devices() {
		fc.st.Held[d.ID] = now.Add(3 * time.Minute)
	}
	ruleSeed(t, e, mem, nil)
	_, body := e.do(t, "GET", "/policy?ok=checked", "admin", nil)
	note := between(body, `data-cooldown`, "</div>")
	if strings.Contains(note, " ,") || !strings.Contains(note, "), and 3 more devices") {
		t.Errorf("the list reads as a sentence:\n%q", note)
	}
	if strings.Count(note, "(from ") != 5 || !strings.Contains(note, "and 3 more devices") {
		t.Errorf("five named, three counted:\n%q", note)
	}
}
