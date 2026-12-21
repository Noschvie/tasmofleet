package model

import "time"

// PolicyCheckResult is how an on-demand policy check ended (#1715).
type PolicyCheckResult string

// Policy check results.
const (
	PolicyCheckCompleted PolicyCheckResult = "completed"
	PolicyCheckCancelled PolicyCheckResult = "cancelled" // by a person; what was read until then counts
	PolicyCheckCutShort  PolicyCheckResult = "cut_short" // by the end of TasmoFleet
	PolicyCheckFailed    PolicyCheckResult = "failed"    // the devices were read, the rules could not be judged
)

// PolicyCheck is one finished on-demand check of the policy rules (Run now, Check now): who started it, and what it
// found. A check that read no device (rate limit, cooldown) is none.
type PolicyCheck struct {
	ID                    int64
	Actor                 string
	StartedAt, FinishedAt time.Time
	Result                PolicyCheckResult
	Devices               int // devices the check set out to read
	Read                  int // of which it asked; fewer only when it did not complete
	Unanswered            int // of Read: gave no complete answer
	Deviating             int // devices that deviate from a rule after the check, fleet-wide
}
