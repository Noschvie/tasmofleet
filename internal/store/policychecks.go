package store

import (
	"context"
	"time"

	"github.com/hellwand/tasmofleet/internal/model"
)

// PolicyCheckStore is implemented by *SQLite: the record of the on-demand policy checks (#1715, migration 0060).
type PolicyCheckStore interface {
	SavePolicyCheck(ctx context.Context, c model.PolicyCheck) (int64, error)
	// ListPolicyChecks lists the checks newest first, at most limit.
	ListPolicyChecks(ctx context.Context, limit int) ([]model.PolicyCheck, error)
	// PrunePolicyChecks deletes the checks started before the given time.
	PrunePolicyChecks(ctx context.Context, before time.Time) (int64, error)
}

var _ PolicyCheckStore = (*SQLite)(nil)

func (s *SQLite) SavePolicyCheck(ctx context.Context, c model.PolicyCheck) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO policy_checks (actor, started_at, finished_at, result, devices, read, unanswered, deviating)
		VALUES (?,?,?,?,?,?,?,?)`, c.Actor, toMS(c.StartedAt), toMS(c.FinishedAt), string(c.Result), c.Devices, c.Read, c.Unanswered, c.Deviating)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

func (s *SQLite) ListPolicyChecks(ctx context.Context, limit int) ([]model.PolicyCheck, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, actor, started_at, finished_at, result, devices, read, unanswered, deviating
		FROM policy_checks ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err below reports iteration problems
	var out []model.PolicyCheck
	for rows.Next() {
		var c model.PolicyCheck
		var started, finished int64
		if err := rows.Scan(&c.ID, &c.Actor, &started, &finished, &c.Result, &c.Devices, &c.Read, &c.Unanswered, &c.Deviating); err != nil {
			return nil, err
		}
		c.StartedAt, c.FinishedAt = fromMS(started), fromMS(finished)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *SQLite) PrunePolicyChecks(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM policy_checks WHERE started_at < ?", toMS(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
