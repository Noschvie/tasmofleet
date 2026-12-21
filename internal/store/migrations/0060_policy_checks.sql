-- 0060_policy_checks: the finished on-demand checks of the policy rules (#1715), for Activity. Additive only.
--
-- One row per check that read devices, written when it ends. devices = what it set out to read, read = what it asked
-- (fewer when it was cancelled or cut short), unanswered is part of read; deviating counts the fleet after the check.
-- Follows the audit retention.
CREATE TABLE policy_checks (
    id          INTEGER PRIMARY KEY,
    actor       TEXT    NOT NULL,
    started_at  INTEGER NOT NULL,
    finished_at INTEGER NOT NULL,
    result      TEXT    NOT NULL,
    devices     INTEGER NOT NULL,
    read        INTEGER NOT NULL,
    unanswered  INTEGER NOT NULL,
    deviating   INTEGER NOT NULL
);
CREATE INDEX policy_checks_started ON policy_checks(started_at);
