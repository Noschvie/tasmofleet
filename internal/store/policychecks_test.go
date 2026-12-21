package store

import (
	"testing"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
)

// Why (#1715): Activity lists the finished checks newest first and must show what was recorded; the audit retention
// removes the old ones and nothing else.
func TestPolicyChecksRoundTripAndPrune(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := t.Context()
	at := time.UnixMilli(1_700_000_000_000)
	old := model.PolicyCheck{Actor: "alice", StartedAt: at, FinishedAt: at.Add(12 * time.Second), Result: model.PolicyCheckCompleted, Devices: 24, Read: 24, Unanswered: 2, Deviating: 3}
	recent := model.PolicyCheck{Actor: "bob", StartedAt: at.Add(time.Hour), FinishedAt: at.Add(time.Hour + time.Second), Result: model.PolicyCheckCancelled, Devices: 24, Read: 5}
	for _, c := range []*model.PolicyCheck{&old, &recent} {
		id, err := s.SavePolicyCheck(ctx, *c)
		if err != nil {
			t.Fatal(err)
		}
		c.ID = id
	}
	got, err := s.ListPolicyChecks(ctx, 10)
	if err != nil || len(got) != 2 || !got[0].StartedAt.Equal(recent.StartedAt) || got[1].Unanswered != 2 || got[1].Deviating != 3 ||
		got[1].Actor != "alice" || got[1].Result != model.PolicyCheckCompleted || !got[1].FinishedAt.Equal(old.FinishedAt) || got[0].Read != 5 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, _ := s.ListPolicyChecks(ctx, 1); len(got) != 1 || got[0].ID != recent.ID {
		t.Errorf("limit 1 is the newest: %+v", got)
	}
	if n, err := s.PrunePolicyChecks(ctx, at.Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if got, _ := s.ListPolicyChecks(ctx, 10); len(got) != 1 || got[0].ID != recent.ID {
		t.Errorf("after the prune: %+v", got)
	}
}
