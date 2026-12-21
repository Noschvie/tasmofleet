package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
	"github.com/hellwand/tasmofleet/internal/policy"
	"github.com/hellwand/tasmofleet/internal/web"
)

// policyCheckStore keeps the finished on-demand checks.
type policyCheckStore interface {
	SavePolicyCheck(ctx context.Context, c model.PolicyCheck) (int64, error)
	ListPolicyChecks(ctx context.Context, limit int) ([]model.PolicyCheck, error)
}

// policyCheckJob is the on-demand live check (Run now, Check now) as a background job (#1715): its reads belong to
// TasmoFleet, not to the request that started it.
//
// It is rate limited: one run at a time, at least liveGap between runs, and a device is not read again within
// liveDeviceCooldown of a read that delivered a value for every setting its rules judge (see cooldownAnchor): a read
// of some other setting (an MQTT stat, the Make compliant verify, a read that failed half way) neither holds a check
// back nor pushes it back (#989). A request over the limit is answered with the cached values and a notice.
type policyCheckJob struct {
	rep   *policyReporter
	store policyCheckStore
	ctx   context.Context //nolint:containedctx // the lifetime of the checks: the app's, never a request's
	spawn func(name string, f func() error)

	mu        sync.Mutex
	st        web.LiveCheck
	lastRun   time.Time
	cancel    context.CancelFunc // of the running check
	cancelled bool               // a person ended the running check
	ended     chan struct{}      // closed when the running check has ended
}

var _ web.PolicyCheck = (*policyCheckJob)(nil)

// Start begins a check unless one runs or the limits leave nothing to read.
func (j *policyCheckJob) Start(ctx context.Context, actor string) (web.LiveStart, error) {
	devs, err := j.rep.devices.ListDevices(ctx)
	if err != nil {
		return "", err
	}
	j.rep.reloadRules(ctx) // the check judges the version the page lists
	t := j.rep.clock()

	j.mu.Lock()
	if j.st.Running {
		j.mu.Unlock()
		return web.LiveJoined, nil
	}
	if !j.lastRun.IsZero() && t.Sub(j.lastRun) < liveGap {
		j.mu.Unlock()
		j.audit(ctx, actor, "policy.live", map[string]any{"devices_read": 0, "throttled": true})
		return web.LiveThrottled, nil
	}
	fresh, held := j.rep.dueForCheck(devs, t)
	j.st = web.LiveCheck{Running: len(fresh) > 0, Held: held,
		PolicyCheck: model.PolicyCheck{Actor: actor, StartedAt: t, Devices: len(fresh)}}
	if len(fresh) == 0 {
		j.st.Result, j.st.FinishedAt = model.PolicyCheckCompleted, t
		j.mu.Unlock()
		j.audit(ctx, actor, "policy.live", map[string]any{"devices_read": 0, "throttled": false})
		return web.LiveNothing, nil
	}
	j.lastRun = t
	rctx, cancel := context.WithCancel(j.ctx)
	j.cancel, j.cancelled, j.ended = cancel, false, make(chan struct{})
	j.mu.Unlock()

	j.audit(ctx, actor, "policy.live", map[string]any{"devices_read": len(fresh), "throttled": false})
	j.spawn("policy-check", func() error {
		defer cancel()
		j.run(rctx, fresh)
		return nil
	})
	return web.LiveStarted, nil
}

// run reads the devices, judges the rules and records the check.
func (j *policyCheckJob) run(ctx context.Context, devs []model.Device) {
	j.rep.readMany(ctx, devs, liveParallel, func(ok bool) {
		j.mu.Lock()
		defer j.mu.Unlock()
		if ctx.Err() != nil {
			return // ended while this device was read: that is no answer missing
		}
		j.st.Read++
		if !ok {
			j.st.Unanswered++
		}
	})
	// What was read is judged and recorded also when the check was cancelled or TasmoFleet is ending.
	sctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	rep, err := j.rep.Report(sctx)

	j.mu.Lock()
	rec := j.st.PolicyCheck
	rec.FinishedAt = j.rep.clock()
	switch {
	case j.cancelled && rec.Read < rec.Devices: // a Cancel after the last device ended nothing
		rec.Result = model.PolicyCheckCancelled
	case ctx.Err() != nil && rec.Read < rec.Devices:
		rec.Result = model.PolicyCheckCutShort
	default:
		rec.Result = model.PolicyCheckCompleted
	}
	j.mu.Unlock()
	if err != nil {
		j.rep.warn("policy check: judging the rules", err)
		rec.Result = model.PolicyCheckFailed
	} else {
		rec.Deviating = policy.FleetTally(rep.Rules, rep.Devices, rep.Outcomes).Deviating
	}
	wctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second) // its own time: slow judging must not lose the row
	defer stop()
	if id, err := j.store.SavePolicyCheck(wctx, rec); err != nil {
		j.rep.warn("policy check: storing the check", err)
	} else {
		rec.ID = id
	}

	j.mu.Lock()
	j.st.PolicyCheck, j.st.Running = rec, false
	close(j.ended)
	j.mu.Unlock()
}

// cancelWait is how long Cancel waits for the reads under way to give up, so that the answer can say how it ended.
const cancelWait = 3 * time.Second

// Cancel ends the running check. The reads under way are given up; the values read so far stay.
func (j *policyCheckJob) Cancel(ctx context.Context, actor string) {
	j.mu.Lock()
	if !j.st.Running {
		j.mu.Unlock()
		return
	}
	first, ended := !j.cancelled, j.ended
	j.cancelled = true
	j.cancel()
	j.mu.Unlock()
	if first {
		j.audit(ctx, actor, "policy.live.cancel", nil)
	}
	select {
	case <-ended:
	case <-ctx.Done():
	case <-time.After(cancelWait):
	}
}

// Status is the running check, else the last one.
func (j *policyCheckJob) Status() web.LiveCheck {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.st // Held is replaced by the next check, never changed
}

// List lists the finished checks.
func (j *policyCheckJob) List(ctx context.Context, limit int) ([]model.PolicyCheck, error) {
	return j.store.ListPolicyChecks(ctx, limit)
}

func (j *policyCheckJob) audit(ctx context.Context, actor, action string, detail map[string]any) {
	if j.rep.audit == nil {
		return
	}
	ev := model.AuditEvent{Actor: actor, Action: action, Target: "fleet"}
	if detail != nil {
		b, _ := json.Marshal(detail) // a plain map always encodes
		ev.Detail = string(b)
	}
	j.rep.audit.Record(ctx, ev)
}

// warn logs a failure of the reporter's background work; an ended context is none.
func (p *policyReporter) warn(msg string, err error) {
	if p.log != nil && !errors.Is(err, context.Canceled) {
		p.log.Warn(msg, "err", err)
	}
}
