package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
)

// fakeCheck is the on-demand live check with the state a test gives it.
type fakeCheck struct {
	start   LiveStart
	err     error
	st      LiveCheck
	list    []model.PolicyCheck
	starts  []string // who
	cancels []string
	ends    model.PolicyCheckResult // what Cancel makes of the running check; "" leaves it running
}

func (f *fakeCheck) Start(_ context.Context, actor string) (LiveStart, error) {
	f.starts = append(f.starts, actor)
	return f.start, f.err
}

func (f *fakeCheck) Cancel(_ context.Context, actor string) {
	f.cancels = append(f.cancels, actor)
	if f.ends != "" {
		f.st.Running, f.st.Result = false, f.ends
	}
}
func (f *fakeCheck) Status() LiveCheck { return f.st }
func (f *fakeCheck) List(context.Context, int) ([]model.PolicyCheck, error) {
	return f.list, nil
}

// runningCheck is a check bob started, 3 of 24 devices done.
func runningCheck() *fakeCheck {
	return &fakeCheck{start: LiveJoined, st: LiveCheck{Running: true, PolicyCheck: model.PolicyCheck{Actor: "test:bob",
		StartedAt: time.Date(2026, 12, 21, 14, 0, 0, 0, time.Local), Devices: 24, Read: 3}}}
}

// liveCheckEnv is the rule pages' environment with the check fc and one stored rule.
func liveCheckEnv(t *testing.T, fc *fakeCheck) (*env, *rulePolicy, string) {
	t.Helper()
	rp := defaultRP()
	e, mem, _ := rulesEnvDeps(t, func(d *Deps) { d.Policy, d.PolicyCheck = rp, fc })
	id := ruleSeed(t, e, mem, nil)
	rp.repRules = []policy.Rule{{ID: id, Command: "SaveData", Want: "0"}}
	return e, rp, id
}

// Why (#1715): the answer to Run now must not wait for the devices. It is a redirect to the page the button stands on
// whatever Start said, so a reload never starts another check, and what Start said is told in words there. Operators
// may run it.
func TestRunNowAnswersAtOnceAndReturnsToItsPage(t *testing.T) {
	cases := []struct {
		name  string
		start LiveStart
		err   error
		res   string
		flash string
	}{
		{"started", LiveStarted, nil, "?ok=checking", ""},
		{"joined", LiveJoined, nil, "?ok=checking", ""},
		{"rate limited", LiveThrottled, nil, "?ok=throttled", "Live check rate-limited, try again in a moment"},
		{"nothing to read", LiveNothing, nil, "?ok=checked", "Live check finished"},
		{"failed", "", errors.New("no database"), "?ok=checkfailed", "The live check could not run"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeCheck{start: c.start, err: c.err}
			e, _, id := liveCheckEnv(t, fc)
			for _, p := range []struct{ key, val, page string }{{"back", "", "/policy"}, {"back", "deviations", "/policy/deviations"}, {"rule", id, "/policy/rules/" + id}} {
				r, _ := e.do(t, "POST", "/policy/live", "operator", url.Values{"csrf": {"tok"}, p.key: {p.val}})
				if want := "/tf" + p.page + c.res; r.StatusCode != 303 || r.Header.Get("Location") != want {
					t.Errorf("%s: %d %q, want %q", p.page, r.StatusCode, r.Header.Get("Location"), want)
				}
				if c.flash == "" {
					continue
				}
				if _, body := e.do(t, "GET", p.page+c.res, "operator", nil); !strings.Contains(body, c.flash) {
					t.Errorf("%s does not say %q", p.page, c.flash)
				}
			}
			if len(fc.starts) != 3 {
				t.Errorf("%d starts, want 3", len(fc.starts))
			}
		})
	}
	e, _, _ := liveCheckEnv(t, &fakeCheck{})
	for _, m := range []string{"/policy/live", "/policy/live/cancel"} {
		if r, _ := e.do(t, "POST", m, "admin", url.Values{"csrf": {"tok"}, "rule": {"bad id"}}); r.StatusCode != 400 {
			t.Errorf("%s with a bad rule = %d, want 400", m, r.StatusCode)
		}
	}
}

// Why (#1715): whoever opens a policy page while a check runs must see that it runs, who started it and how far it is,
// and be able to end it.
func TestPolicyPagesShowTheRunningCheckAndCancel(t *testing.T) {
	e, _, id := liveCheckEnv(t, runningCheck())
	for _, p := range []struct{ path, query, field string }{
		{"/policy", "back=", `name="back" value=""`},
		{"/policy/deviations", "back=deviations", `name="back" value="deviations"`},
		{"/policy/rules/" + id, "rule=" + id, `name="rule" value="` + id + `"`},
	} {
		_, body := e.do(t, "GET", p.path, "operator", nil)
		for _, w := range []string{"started by test:bob at", "3 of 24 devices", `hx-get="/tf/policy/live?` + p.query + `"`, `action="/tf/policy/live/cancel"`, p.field} {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q", p.path, w)
			}
		}
	}
	if _, body := e.do(t, "GET", "/policy", "admin", nil); strings.Contains(body, ">Run now<") {
		t.Error("the tile offers Cancel instead of Run now while the check runs")
	}
}

// Why (#1715): when the check ends, a tab loads its result by itself. The rule page may hold unsaved edits, so it must
// never be loaded again: it gets the result in words and the event that has its numbers drawn again.
func TestLiveProgressLeadsToTheResult(t *testing.T) {
	fc := runningCheck()
	e, rp, id := liveCheckEnv(t, fc)
	hx := []string{"HX-Request", "true"}
	r, body := e.do(t, "GET", "/policy/live?back=deviations", "operator", nil, hx...)
	if r.StatusCode != 200 || strings.TrimSpace(body) != "3 of 24 devices" || r.Header.Get("HX-Redirect") != "" {
		t.Fatalf("running: %d %q %q", r.StatusCode, body, r.Header.Get("HX-Redirect"))
	}

	fc.st.Running = false
	for res, word := range map[model.PolicyCheckResult]string{model.PolicyCheckCompleted: "checked", model.PolicyCheckCancelled: "checkcancelled",
		model.PolicyCheckFailed: "checkfailed", model.PolicyCheckCutShort: "checkcut", "": "checkcut"} { // "": a restart forgot the check the page waits for
		fc.st.Result = res
		r, _ = e.do(t, "GET", "/policy/live?back=deviations", "operator", nil, hx...)
		if got := r.Header.Get("HX-Redirect"); got != "/tf/policy/deviations?ok="+word {
			t.Errorf("%s: %q", res, got)
		}
	}
	fc.st.Result = model.PolicyCheckCompleted
	// Why: the check of one person reloads the tab of another, who may have filtered it.
	r, _ = e.do(t, "GET", "/policy/live?back=deviations", "operator", nil, append(hx, "HX-Current-URL", "http://tf.test/tf/policy/deviations?ok=checking&q=attic&show=required")...)
	if got := r.Header.Get("HX-Redirect"); got != "/tf/policy/deviations?ok=checked&q=attic&show=required" {
		t.Errorf("the filter is lost: %q", got)
	}

	fc.st.Result = model.PolicyCheckCompleted
	fc.st.Held = map[model.DeviceID]time.Time{1: time.Now().Add(3 * time.Minute)}
	rp.repRules, rp.judged = nil, []policy.Outcome{{DeviceID: 1, RuleID: id, Kind: policy.OutcomeUnknown}}
	r, body = e.do(t, "GET", "/policy/live?rule="+id, "admin", nil, hx...)
	if r.Header.Get("HX-Redirect") != "" || r.Header.Get("HX-Trigger") != `{"policy-checked":""}` || r.Header.Get("HX-Retarget") != "#rule-check" {
		t.Errorf("rule page headers: %v", r.Header)
	}
	if !strings.Contains(body, "Live check finished") || !strings.Contains(body, "data-cooldown") {
		t.Errorf("rule page result:\n%s", body)
	}
	for role, w := range map[string]string{"admin": `policy-checked from:body"`, "operator": `class="devlive" hx-get="/tf/policy/rules/` + id + `"`} {
		if _, page := e.do(t, "GET", "/policy/rules/"+id, role, nil); !strings.Contains(page, w) {
			t.Errorf("%s: nothing on the rule page follows the event", role)
		}
	}
}

// Why (#1715): Cancel says how the check ended, also when it finished just before the click. While a slow device still
// holds it up the page keeps showing it instead of claiming an end.
func TestCancelLiveCheckComesBackWithTheResult(t *testing.T) {
	for _, c := range []struct {
		ends model.PolicyCheckResult
		loc  string
	}{{model.PolicyCheckCancelled, "/tf/policy?ok=checkcancelled"}, {model.PolicyCheckCompleted, "/tf/policy?ok=checked"}, {"", "/tf/policy"}} {
		fc := runningCheck()
		fc.ends = c.ends
		e, _, _ := liveCheckEnv(t, fc)
		r, _ := e.do(t, "POST", "/policy/live/cancel", "operator", url.Values{"csrf": {"tok"}, "back": {""}})
		if r.StatusCode != 303 || r.Header.Get("Location") != c.loc || len(fc.cancels) != 1 {
			t.Errorf("%q: %d %q, %d cancels", c.ends, r.StatusCode, r.Header.Get("Location"), len(fc.cancels))
		}
	}
}

// Why (#1715): a small fleet answers before the page after Run now is built. The page must then lead to the result: an
// idle page looks as if the button did nothing.
func TestCheckThatEndedBeforeItsPageShowsTheResult(t *testing.T) {
	fc := &fakeCheck{st: LiveCheck{PolicyCheck: model.PolicyCheck{Result: model.PolicyCheckCompleted}}}
	e, _, id := liveCheckEnv(t, fc)
	for _, p := range []string{"/policy", "/policy/deviations", "/policy/rules/" + id} {
		if r, _ := e.do(t, "GET", p+"?ok=checking", "operator", nil); r.StatusCode != 303 || r.Header.Get("Location") != "/tf"+p+"?ok=checked" {
			t.Errorf("%s: %d %q", p, r.StatusCode, r.Header.Get("Location"))
		}
	}
	fc.st.Running = true
	if r, body := e.do(t, "GET", "/policy?ok=checking", "operator", nil); r.StatusCode != 200 || !strings.Contains(body, "Checking") {
		t.Errorf("a running check: %d", r.StatusCode)
	}
}

// endingPolicy is a policy whose check ends while a page reads its report.
type endingPolicy struct {
	*rulePolicy
	fc *fakeCheck
}

func (p endingPolicy) Report(ctx context.Context) (PolicyReport, error) {
	rep, err := p.rulePolicy.Report(ctx)
	p.fc.st.Running, p.fc.st.Result = false, model.PolicyCheckCompleted
	return rep, err
}

// Why (#1715): the values of a page are read before the check ends, so a page that says "idle" then would keep the old
// numbers for ever. It shows the check as running, and its next progress request brings the result.
func TestCheckThatEndsWhileThePageIsBuiltStillLeadsToTheResult(t *testing.T) {
	for _, p := range []string{"/policy", "/policy/deviations", "/policy/rules/"} {
		fc := runningCheck()
		rp := defaultRP()
		e, mem, _ := rulesEnvDeps(t, func(d *Deps) { d.Policy, d.PolicyCheck = endingPolicy{rp, fc}, fc })
		id := ruleSeed(t, e, mem, nil)
		rp.repRules = []policy.Rule{{ID: id, Command: "SaveData", Want: "0"}}
		if strings.HasSuffix(p, "/") {
			p += id
		}
		if _, body := e.do(t, "GET", p, "operator", nil); !strings.Contains(body, `hx-get="/tf/policy/live?`) {
			t.Errorf("%s does not ask for the end of the check", p)
		}
	}
}

// Why (#1715): the rule page may hold unsaved edits. Its Cancel is answered in place, never with another page.
func TestCancelOnTheRulePageStaysThere(t *testing.T) {
	fc := runningCheck()
	fc.ends = model.PolicyCheckCancelled
	e, _, id := liveCheckEnv(t, fc)
	if _, body := e.do(t, "GET", "/policy/rules/"+id, "admin", nil); !strings.Contains(body, `hx-post="/tf/policy/live/cancel"`) {
		t.Error("Cancel leaves the rule page")
	}
	r, body := e.do(t, "POST", "/policy/live/cancel", "admin", url.Values{"csrf": {"tok"}, "rule": {id}}, "HX-Request", "true")
	if r.StatusCode != 200 || r.Header.Get("HX-Redirect") != "" || r.Header.Get("HX-Retarget") != "#rule-check" || !strings.Contains(body, "Live check cancelled") {
		t.Errorf("%d %v\n%s", r.StatusCode, r.Header, body)
	}
}

// Why (#1715): a finished check belongs in Activity like any other work on the fleet: who, how long, how many devices,
// what it found. It lists no devices, so the history of one device leaves it out.
func TestActivityListsFinishedPolicyChecks(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	fc := &fakeCheck{list: []model.PolicyCheck{
		{ID: 7, Actor: "test:alice", StartedAt: at, FinishedAt: at.Add(12 * time.Second), Result: model.PolicyCheckCompleted, Devices: 24, Read: 24, Unanswered: 2, Deviating: 3},
		{ID: 6, Actor: "test:bob", StartedAt: at.Add(-time.Hour), FinishedAt: at.Add(-time.Hour), Result: model.PolicyCheckCancelled, Devices: 24, Read: 5, Deviating: 3},
	}}
	e := setupWith(t, func(d *Deps) {
		d.Policy, d.PolicyCheck = noPolicy{}, fc
		d.OTA, d.Jobs, d.Firmware, d.Batches = &fakeOTA{}, &fakeJobs{}, &fakeFW{}, fakeBatches{}
	})
	_, body := e.do(t, "GET", "/transactions", "operator", nil)
	for _, w := range []string{"CHK-0007", "22\u00a0read · 2\u00a0no\u00a0answer · 3\u00a0deviating", "Completed with warnings", "test:alice · ", " · took 12 s",
		"CHK-0006", "5\u00a0of\u00a024\u00a0read", `href="/tf/policy/deviations"`} {
		if !strings.Contains(body, w) {
			t.Errorf("Activity lacks %q", w)
		}
	}
	if strings.Index(body, "CHK-0007") > strings.Index(body, "CHK-0006") {
		t.Error("newest first")
	}
	if _, body := e.do(t, "GET", "/transactions?device=1", "operator", nil); strings.Contains(body, "CHK-") {
		t.Error("a check names no devices: one device's history must not claim it")
	}
}
