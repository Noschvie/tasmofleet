package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
	"github.com/hellwand/tasmofleet/internal/web"
)

// checksMem keeps the finished checks in memory.
type checksMem struct {
	mu   sync.Mutex
	recs []model.PolicyCheck
}

func (m *checksMem) SavePolicyCheck(_ context.Context, c model.PolicyCheck) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ID = int64(len(m.recs) + 1)
	m.recs = append(m.recs, c)
	return c.ID, nil
}

func (m *checksMem) ListPolicyChecks(context.Context, int) ([]model.PolicyCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recs, nil
}

// liveReport is a report made right after an on-demand check, with what the check itself said.
type liveReport struct {
	web.PolicyReport
	LiveThrottled bool
	Cooldown      map[model.DeviceID]time.Time
}

var (
	testJobsMu sync.Mutex
	testJobs   = map[*policyReporter]*policyCheckJob{}
)

// checkNow is a Run now that is waited for: the check runs inside Start. A reporter keeps its job over several calls,
// and with it the rate limit.
func checkNow(t *testing.T, rep *policyReporter, actor string) (liveReport, error) {
	t.Helper()
	testJobsMu.Lock()
	j := testJobs[rep]
	if j == nil {
		j = &policyCheckJob{rep: rep, store: &checksMem{}, ctx: context.Background(), spawn: func(_ string, f func() error) { _ = f() }} // f never fails
		testJobs[rep] = j
		t.Cleanup(func() { testJobsMu.Lock(); delete(testJobs, rep); testJobsMu.Unlock() })
	}
	testJobsMu.Unlock()
	st, err := j.Start(t.Context(), actor)
	if err != nil {
		return liveReport{}, err
	}
	r, err := rep.Report(t.Context())
	return liveReport{PolicyReport: r, LiveThrottled: st == web.LiveThrottled, Cooldown: j.Status().Held}, err
}

// gateReader holds every read until it is let go or its context ends; device 3 never answers.
type gateReader struct {
	started chan model.DeviceID
	gate    chan struct{}
}

func (g *gateReader) ReadKeys(ctx context.Context, id model.DeviceID, _ []string) (map[string]string, error) {
	g.started <- id
	select {
	case <-g.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if id == 3 {
		return nil, errors.New("timeout")
	}
	return map[string]string{"SaveData": "1"}, nil
}

type jobEnv struct {
	*policyCheckJob
	rd    *gateReader
	recs  *checksMem
	aud   *auditSink
	ended chan struct{} // the check's goroutine has returned
	stop  context.CancelFunc
}

// newJobEnv is a check over n devices that deviate (SaveData 1, wanted 0) and run in the background.
func newJobEnv(t *testing.T, n int) *jobEnv {
	t.Helper()
	var devs fakeLister
	for i := range n {
		devs = append(devs, model.Device{ID: model.DeviceID(i + 1), Name: string(rune('a' + i))})
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	e := &jobEnv{rd: &gateReader{started: make(chan model.DeviceID, n), gate: make(chan struct{})}, recs: &checksMem{}, aud: &auditSink{},
		ended: make(chan struct{}, 1), stop: stop}
	rep := &policyReporter{rules: []policy.Rule{{ID: "r1", Command: "SaveData", Want: "0"}}, devices: devs, backups: fakeBackupSvc{}, reader: e.rd, audit: e.aud}
	e.policyCheckJob = &policyCheckJob{rep: rep, store: e.recs, ctx: ctx, spawn: func(_ string, f func() error) {
		go func() { _ = f(); e.ended <- struct{}{} }() // f never fails
	}}
	return e
}

func (e *jobEnv) start(ctx context.Context, t *testing.T, actor string, want web.LiveStart) {
	t.Helper()
	got, err := e.Start(ctx, actor)
	if err != nil || got != want {
		t.Fatalf("Start(%s) = %q, %v; want %q", actor, got, err, want)
	}
}

// Why (#1715): the check ran inside the request, so a closed tab or a proxy timeout cut it short. It must go on after
// the request that started it is over, and its record says who, how many, and what it found.
func TestLiveCheckOutlivesTheRequestThatStartedIt(t *testing.T) {
	e := newJobEnv(t, 3)
	req, gone := context.WithCancel(t.Context())
	e.start(req, t, "alice", web.LiveStarted) // returns while every device still waits
	gone()
	if st := e.Status(); !st.Running || st.Actor != "alice" || st.Devices != 3 || st.Read != 0 {
		t.Fatalf("running: %+v", st)
	}
	close(e.rd.gate)
	<-e.ended
	st := e.Status()
	if st.Running || st.Result != model.PolicyCheckCompleted || st.Read != 3 || st.Unanswered != 1 || st.Deviating != 2 {
		t.Fatalf("finished: %+v", st)
	}
	if len(e.recs.recs) != 1 || e.recs.recs[0].Actor != "alice" || e.recs.recs[0].Deviating != 2 || st.ID != 1 {
		t.Fatalf("the record for Activity: %+v", e.recs.recs)
	}
}

// Why (#1715): a second Run now must not double the traffic to the devices; it joins the one that runs, whoever
// started it.
func TestSecondRunNowJoinsTheRunningCheck(t *testing.T) {
	e := newJobEnv(t, 2)
	e.start(t.Context(), t, "alice", web.LiveStarted)
	e.start(t.Context(), t, "bob", web.LiveJoined)
	close(e.rd.gate)
	<-e.ended
	if n := len(e.rd.started); n != 2 {
		t.Errorf("%d reads for 2 devices", n)
	}
	if st := e.Status(); st.Actor != "alice" || len(e.recs.recs) != 1 {
		t.Errorf("one check, alice's: %+v, %d records", st, len(e.recs.recs))
	}
}

// Why (#1715): Cancel has to stop the reads that wait for a dead device and must not ask the devices that are still to
// come. A device given up half way is not one that did not answer.
func TestCancelEndsTheCheckAndAsksNoFurtherDevice(t *testing.T) {
	e := newJobEnv(t, 9)
	e.start(t.Context(), t, "alice", web.LiveStarted)
	for range liveParallel {
		<-e.rd.started
	}
	e.Cancel(t.Context(), "bob") // waits for the end
	st := e.Status()
	if st.Running || st.Result != model.PolicyCheckCancelled || st.Unanswered != 0 {
		t.Fatalf("after Cancel: %+v", st)
	}
	if n := len(e.rd.started); n != 0 {
		t.Errorf("%d devices were asked after Cancel", n)
	}
	if len(e.recs.recs) != 1 || e.recs.recs[0].Result != model.PolicyCheckCancelled {
		t.Errorf("Activity shows the cancelled check: %+v", e.recs.recs)
	}
	last := e.aud.events[len(e.aud.events)-1]
	if last.Action != "policy.live.cancel" || last.Actor != "bob" {
		t.Errorf("who cancelled is audited: %+v", last)
	}
	e.Cancel(t.Context(), "bob") // nothing runs: no second entry
	if n := len(e.aud.events); n != 2 {
		t.Errorf("%d audit entries, want the start and one cancel", n)
	}
}

// Why: when TasmoFleet ends during a check, Activity must not claim that somebody cancelled it or that it finished.
func TestCheckCutShortByTheEndOfTasmoFleetSaysSo(t *testing.T) {
	e := newJobEnv(t, 2)
	e.start(t.Context(), t, "alice", web.LiveStarted)
	<-e.rd.started
	e.stop()
	<-e.ended
	if len(e.recs.recs) != 1 || e.recs.recs[0].Result != model.PolicyCheckCutShort {
		t.Fatalf("record: %+v", e.recs.recs)
	}
}

// Why: a check that read nothing (the cooldown holds every device) is no work done: it starts no job and leaves no
// row in Activity, but the page still learns which devices were left alone.
func TestCheckWithNothingToReadLeavesNoRecord(t *testing.T) {
	e := newJobEnv(t, 1)
	e.rep.vals.put(1, map[string]string{"SaveData": "0"}, time.Now())
	e.start(t.Context(), t, "alice", web.LiveNothing)
	if st := e.Status(); st.Running || len(st.Held) != 1 || len(e.recs.recs) != 0 {
		t.Errorf("status %+v, records %+v", st, e.recs.recs)
	}
}
