package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
	"github.com/hellwand/tasmofleet/internal/web/ui"
)

// The on-demand live check (Run now, Check now) is a background job (#1715): the request only starts it, so a closed
// tab or a proxy timeout does not cut it short. While it runs the pages show its progress and Cancel; when it ends
// they load the result, and the finished check is a row of Activity.

// PolicyCheck runs the on-demand live check, one at a time.
type PolicyCheck interface {
	// Start begins a check for actor and returns at once; ctx is only for what it looks up before that.
	Start(ctx context.Context, actor string) (LiveStart, error)
	// Cancel ends the running check, if one runs, and waits a moment for it.
	Cancel(ctx context.Context, actor string)
	// Status is the running check, else the last one since the start (zero: none).
	Status() LiveCheck
	// List lists the finished checks newest first.
	List(ctx context.Context, limit int) ([]model.PolicyCheck, error)
}

// LiveStart is what Start did.
type LiveStart string

// Answers of Start.
const (
	LiveStarted   LiveStart = "started"
	LiveJoined    LiveStart = "joined"    // one was running already: it goes on, nothing new was started
	LiveThrottled LiveStart = "throttled" // the last one ran a moment ago
	LiveNothing   LiveStart = "nothing"   // no device to read now: the cooldown holds them, or there is none
)

// LiveCheck is the state of the on-demand check.
type LiveCheck struct {
	Running bool
	model.PolicyCheck
	// Held is the devices this check did not read again because every setting the rules judge on them was read less
	// than LiveDeviceCooldown ago (#989), each with the time its next read is possible.
	Held map[model.DeviceID]time.Time
}

func (h *handler) registerPolicyCheck(route func(string, func(http.Handler) http.Handler, http.HandlerFunc), op func(http.Handler) http.Handler) {
	if h.d.Policy == nil || h.d.PolicyCheck == nil {
		return
	}
	route("POST "+policyPath+"/live", op, h.liveCheck)
	route("GET "+policyPath+"/live", op, h.liveProgress)
	route("POST "+policyPath+"/live/cancel", op, h.liveCancel)
}

// liveStatus is the state of the check, zero without the service.
func (h *handler) liveStatus() LiveCheck {
	if h.d.PolicyCheck == nil {
		return LiveCheck{}
	}
	return h.d.PolicyCheck.Status()
}

// livePage is the page a live check form or its progress belongs to: the rule page (rule=<id>), Deviating devices
// (back=deviations) or the overview; false for a malformed rule id.
func livePage(v url.Values) (string, bool) {
	if id := v.Get("rule"); id != "" {
		return rulesPath + "/" + id, policy.RuleIDRe.MatchString(id)
	}
	if v.Get("back") == "deviations" {
		return policyDevPath, true
	}
	return policyPath, true
}

// liveCheck is POST /policy/live. It starts the check (or joins the running one) and goes back to the page the
// button stands on, which shows the progress.
func (h *handler) liveCheck(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page, ok := livePage(r.PostForm)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	res := "?ok=" + checkingWord
	switch st, err := h.d.PolicyCheck.Start(r.Context(), actor(r)); {
	case err != nil:
		h.log.WarnContext(r.Context(), "policy live check failed", "err", err)
		res = "?ok=checkfailed"
	case st == LiveThrottled:
		res = "?ok=throttled"
	case st == LiveNothing:
		res = "?ok=checked"
	}
	redirect(w, r, page+res)
}

// checkingWord is ok= on the way from the start of a check to its page.
const checkingWord = "checking"

// checkOver leads from the start of a check to its result when the check ended before its page was built (a small
// fleet answers in no time): without it the page would say nothing at all. st is the state the page would show.
func checkOver(w http.ResponseWriter, r *http.Request, page string, st LiveCheck) bool {
	if r.Method != http.MethodGet || r.URL.Query().Get("ok") != checkingWord || st.Running {
		return false
	}
	redirect(w, r, page+"?ok="+liveResult(st))
	return true
}

// liveCancel is POST /policy/live/cancel. A check that ended in the meantime is no error: the page shows its result.
// The rule page asks by htmx and gets the answer of its progress, because leaving it would drop unsaved edits.
func (h *handler) liveCancel(w http.ResponseWriter, r *http.Request) {
	f, ok := strictForm(w, r, []string{"csrf", "rule", "back"}, nil)
	if !ok {
		return
	}
	page, ok := livePage(f)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.d.PolicyCheck.Cancel(r.Context(), actor(r))
	st := h.liveStatus()
	if id := f.Get("rule"); id != "" && r.Header.Get("HX-Request") != "" {
		h.ruleProgress(w, r, id, st)
		return
	}
	if st.Running { // a device still holds it up: the page shows it until it ends
		redirect(w, r, page)
		return
	}
	redirect(w, r, page+"?ok="+liveResult(st))
}

// liveResult is the ok= word for how the last check ended.
func liveResult(c LiveCheck) string {
	switch c.Result {
	case model.PolicyCheckCancelled:
		return "checkcancelled"
	case model.PolicyCheckFailed:
		return "checkfailed"
	case model.PolicyCheckCompleted:
		return "checked"
	case model.PolicyCheckCutShort:
	}
	return "checkcut" // also without any result: TasmoFleet was restarted while the page was waiting for one
}

// liveFlash says in words what ok= means on the policy pages and the rule page; "" for a word of something else.
func liveFlash(ok string) string {
	switch ok {
	case "checked":
		return "Live check finished"
	case "checkcancelled":
		return "Live check cancelled · values read until then are kept"
	case "checkcut":
		return "TasmoFleet was restarted during the live check, start it again"
	case "throttled":
		return "Live check rate-limited, try again in a moment"
	case "checkfailed":
		return "The live check could not run"
	}
	return ""
}

// liveTabFlash is liveFlash on a tab that knows the fleet's result.
func liveTabFlash(ok string, head policyHead) string {
	f := liveFlash(ok)
	if ok == "checked" && head.Sum != nil {
		f += " · " + deviateText(head.Fleet.Deviating)
	}
	return f
}

// liveProgress is GET /policy/live, which a page asks every two seconds while a check runs: the progress in words, and
// once the check ended the way to its result. A tab loads itself again. The rule page may hold unsaved edits, so it is
// not loaded again: its line says that the check finished and the event policy-checked has the numbers drawn again
// (the editor's preview for the draft in the form, else the page's own part).
func (h *handler) liveProgress(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, ok := livePage(q)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	st := h.liveStatus()
	if id := q.Get("rule"); id != "" {
		h.ruleProgress(w, r, id, st)
		return
	}
	if st.Running {
		h.component(w, r, http.StatusOK, liveProg(liveProgressText(st)))
		return
	}
	// the tab comes back as it was, with its filter
	keep := url.Values{}
	if cur, err := url.Parse(r.Header.Get("HX-Current-URL")); err == nil && strings.HasSuffix(cur.Path, page) {
		keep = cur.Query()
	}
	keep.Set("ok", liveResult(st))
	redirect(w, r, page+"?"+keep.Encode())
}

// ruleProgress answers the rule page: the progress, or the end of the check and the event that has the numbers drawn.
func (h *handler) ruleProgress(w http.ResponseWriter, r *http.Request, id string, st LiveCheck) {
	if st.Running {
		h.component(w, r, http.StatusOK, liveProg(liveProgressText(st)))
		return
	}
	rep, err := h.d.Policy.Report(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	setHXTrigger(w, map[string]string{"policy-checked": ""})
	w.Header().Set("HX-Retarget", "#rule-check")
	w.Header().Set("HX-Reswap", "innerHTML")
	now := h.d.Clock.Now()
	h.component(w, r, http.StatusOK, ruleCheck(ruleCheckView{Done: liveFlash(liveResult(st)), Until: heldUntil(st.Held, rep, id, now), Now: now}))
}

// liveProgressText is how far the check is: "3 of 24 devices".
func liveProgressText(c LiveCheck) string {
	return fmt.Sprintf("%d of %s", c.Read, plural(c.Devices, "device"))
}

// liveRun is the running check on a page: its progress asks Poll, Cancel posts with Field.
type liveRun struct {
	By, Progress, Poll string
	Started            time.Time
	FieldKey, FieldVal string // rule=<id> or back=<tab>: the page both come back to
}

// liveRun is the running check for the page key=val names; nil when none runs.
func (h *handler) liveRun(st LiveCheck, base, key, val string) *liveRun {
	if !st.Running {
		return nil
	}
	return &liveRun{By: h.pr.Text(st.Actor), Progress: liveProgressText(st), Started: st.StartedAt, FieldKey: key, FieldVal: val,
		Poll: base + policyPath + "/live?" + url.Values{key: {val}}.Encode()}
}

// liveCancelAttrs have the rule page cancel without leaving it: it may hold unsaved edits.
func liveCancelAttrs(base string, c liveRun) templ.Attributes {
	if c.FieldKey != "rule" {
		return nil
	}
	return templ.Attributes{"hx-post": base + policyPath + "/live/cancel", "hx-target": "#live-prog", "hx-swap": "innerHTML"}
}

// ruleCheckView is the check on the rule page: running, or just ended with the cooldown's note.
type ruleCheckView struct {
	Base, CSRF string
	Run        *liveRun
	Done       string // the check ended while the page was open: its result in words
	// Until: devices of this rule were left alone because they were read recently (#989), the last of them can be read
	// again then; zero when there is none.
	Until, Now time.Time
}

// ruleLiveAttrs has the page's own numbers drawn again when a check ended. With the editor its preview does that, for
// the draft in the form.
func ruleLiveAttrs(p rulePageView) templ.Attributes {
	if p.Editor != nil {
		return nil
	}
	q := url.Values{}
	if p.Show != "" {
		q.Set("show", p.Show)
	}
	if p.All {
		q.Set("all", "1")
	}
	at := p.Base + rulesPath + "/" + p.ID
	if len(q) > 0 {
		at += "?" + q.Encode()
	}
	return templ.Attributes{"hx-get": at, "hx-trigger": "policy-checked from:body", "hx-select": ".devlive", "hx-swap": "outerHTML"}
}

// heldUntil is the time the last of the devices the rule judges, and the cooldown held back, can be read again; zero
// when the cooldown held none of them, or it is over. A device the rule does not judge (out of scope, excepted,
// shadowed) says nothing about the rule's result (#989).
func heldUntil(held map[model.DeviceID]time.Time, rep PolicyReport, ruleID string, now time.Time) time.Time {
	var last time.Time
	for _, o := range rep.Outcomes {
		if o.RuleID != ruleID || o.Kind == policy.OutcomeExcepted || o.Kind == policy.OutcomeShadowed {
			continue
		}
		if at, ok := held[o.DeviceID]; ok && at.After(last) && at.After(now) {
			last = at
		}
	}
	return last
}

// checksLimit is how many finished checks Activity lists at most; the audit retention prunes them anyway.
const checksLimit = 200

// checkRow is one finished check as a row of the Activity history.
func (h *handler) checkRow(c model.PolicyCheck, base string, now time.Time) txHistRow {
	row := txHistRow{ID: fmt.Sprintf("CHK-%04d", c.ID), Title: "Policy live check", Devices: checkCounts(c), By: h.pr.Text(c.Actor),
		When: ui.StampRelativeText(now, c.StartedAt), At: c.StartedAt.Format(time.RFC3339), Href: base + policyDevPath,
		Suffix: " · took " + shortDuration(max(time.Second, c.FinishedAt.Sub(c.StartedAt)))}
	switch c.Result {
	case model.PolicyCheckCancelled:
		row.Result, row.Tone = label(model.JobCancelled), ui.ToneNeutral
	case model.PolicyCheckCutShort:
		row.Result, row.Tone = "Cut short", ui.ToneWarn
	case model.PolicyCheckFailed:
		row.Result, row.Tone = label(model.JobFailed), ui.ToneDanger
	case model.PolicyCheckCompleted:
		row.Result, row.Tone = label(model.JobSucceeded), ui.ToneOK
		if c.Unanswered > 0 {
			row.Result, row.Tone = "Completed with warnings", ui.ToneWarn
		}
	}
	return row
}

// checkCounts is a check's Devices cell: each count keeps its word on one line (U+00A0), as in runCounts. The rules
// were not judged after a failed check, so it has no deviating count.
func checkCounts(c model.PolicyCheck) string {
	s := fmt.Sprintf("%d\u00a0read", c.Read-c.Unanswered)
	if c.Read < c.Devices {
		s = fmt.Sprintf("%d\u00a0of\u00a0%d\u00a0read", c.Read-c.Unanswered, c.Devices)
	}
	if c.Unanswered > 0 {
		s += fmt.Sprintf(" · %d\u00a0no\u00a0answer", c.Unanswered)
	}
	if c.Result != model.PolicyCheckFailed {
		s += fmt.Sprintf(" · %d\u00a0deviating", c.Deviating)
	}
	return s
}
