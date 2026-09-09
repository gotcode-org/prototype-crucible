// Package store implements SQLite-backed persistence for runs, schedules,
// job events, log chunks, and API tokens.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// Store provides all database operations used by the server.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at path and runs migrations.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("opening db %q: %w", path, err)
	}
	db.SetMaxOpenConns(1) // SQLite: single writer
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("migrating db: %w", err)
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error { return s.db.Close() }

// ---------------------------------------------------------------------------
// Migrations
// ---------------------------------------------------------------------------

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS api_tokens (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    token_hash  TEXT NOT NULL UNIQUE,
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_used   DATETIME,
    expires_at  DATETIME,
    revoked     INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS schedules (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    config_path  TEXT NOT NULL,
    trigger_type INTEGER NOT NULL,
    cron_expr    TEXT,
    run_at       DATETIME,
    env_json     TEXT NOT NULL DEFAULT '{}',
    enabled      INTEGER NOT NULL DEFAULT 1,
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS runs (
    id          TEXT PRIMARY KEY,
    schedule_id TEXT,
    config_path TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'running',
    started_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at DATETIME,
    FOREIGN KEY(schedule_id) REFERENCES schedules(id)
);

CREATE TABLE IF NOT EXISTS job_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      TEXT NOT NULL,
    job_name    TEXT NOT NULL,
    group_name  TEXT NOT NULL,
    state       TEXT NOT NULL,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    recorded_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY(run_id) REFERENCES runs(id)
);

CREATE TABLE IF NOT EXISTS job_logs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      TEXT NOT NULL,
    job_name    TEXT NOT NULL,
    stream      TEXT NOT NULL,
    data        TEXT NOT NULL,
    recorded_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY(run_id) REFERENCES runs(id)
);

CREATE INDEX IF NOT EXISTS idx_runs_status      ON runs(status);
CREATE INDEX IF NOT EXISTS idx_runs_started     ON runs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_job_events_run   ON job_events(run_id);
CREATE INDEX IF NOT EXISTS idx_job_logs_run     ON job_logs(run_id, job_name);
`)
	return err
}

// ---------------------------------------------------------------------------
// Token operations (implements auth.TokenStore interface)
// ---------------------------------------------------------------------------

// TokenRecord holds a persisted API token row.
type TokenRecord struct {
	ID        string
	Name      string
	TokenHash string
	CreatedAt time.Time
	LastUsed  *time.Time
	ExpiresAt *time.Time
	Revoked   bool
}

// CreateToken inserts a new API token (hashed).
func (s *Store) CreateToken(ctx context.Context, id, name, tokenHash string, expiresAt *time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_tokens (id, name, token_hash, expires_at) VALUES (?, ?, ?, ?)`,
		id, name, tokenHash, nullTime(expiresAt),
	)
	return err
}

// ValidateToken checks whether the token hash is valid and not expired/revoked.
func (s *Store) ValidateToken(ctx context.Context, tokenHash string) (bool, error) {
	var revoked bool
	var expiresAt sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT revoked, expires_at FROM api_tokens WHERE token_hash = ?`,
		tokenHash,
	).Scan(&revoked, &expiresAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if revoked {
		return false, nil
	}
	if expiresAt.Valid && time.Now().After(expiresAt.Time) {
		return false, nil
	}
	return true, nil
}

// UpdateTokenLastUsed updates the last_used timestamp for a token.
func (s *Store) UpdateTokenLastUsed(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE api_tokens SET last_used = ? WHERE token_hash = ?`,
		time.Now(), tokenHash,
	)
	return err
}

// RevokeToken marks a token as revoked by ID.
func (s *Store) RevokeToken(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE api_tokens SET revoked = 1 WHERE id = ?`, id,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("token %q not found", id)
	}
	return nil
}

// ListTokens returns all token records (excluding the hash).
func (s *Store) ListTokens(ctx context.Context) ([]TokenRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, created_at, last_used, expires_at, revoked FROM api_tokens ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []TokenRecord
	for rows.Next() {
		var r TokenRecord
		var lastUsed, expiresAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.Name, &r.CreatedAt, &lastUsed, &expiresAt, &r.Revoked); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			r.LastUsed = &lastUsed.Time
		}
		if expiresAt.Valid {
			r.ExpiresAt = &expiresAt.Time
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TokenCount returns the total number of active (non-revoked) tokens.
func (s *Store) TokenCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_tokens WHERE revoked = 0`).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------------------
// Run operations
// ---------------------------------------------------------------------------

// RunRecord holds a persisted run row.
type RunRecord struct {
	ID         string
	ScheduleID string
	ConfigPath string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// CreateRun inserts a new run record.
func (s *Store) CreateRun(ctx context.Context, id, scheduleID, configPath string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (id, schedule_id, config_path, status, started_at) VALUES (?, ?, ?, 'running', ?)`,
		id, nullString(scheduleID), configPath, time.Now(),
	)
	return err
}

// FinishRun updates a run's status and finished_at timestamp.
func (s *Store) FinishRun(ctx context.Context, id, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE runs SET status = ?, finished_at = ? WHERE id = ?`,
		status, time.Now(), id,
	)
	return err
}

// GetRun fetches a single run by ID.
func (s *Store) GetRun(ctx context.Context, id string) (*RunRecord, error) {
	var r RunRecord
	var finishedAt sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(schedule_id,''), config_path, status, started_at, finished_at FROM runs WHERE id = ?`, id,
	).Scan(&r.ID, &r.ScheduleID, &r.ConfigPath, &r.Status, &r.StartedAt, &finishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if finishedAt.Valid {
		r.FinishedAt = &finishedAt.Time
	}
	return &r, nil
}

// HasActiveRunForSchedule checks if there is any run currently executing for a schedule.
func (s *Store) HasActiveRunForSchedule(ctx context.Context, scheduleID string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM runs WHERE schedule_id = ? AND status = 'running'`, scheduleID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// ListRuns returns paginated runs, optionally filtered by status, job name, cluster name, or date.
func (s *Store) ListRuns(ctx context.Context, limit, offset int, statusFilter, jobFilter, clusterFilter, dateFilter string) ([]RunRecord, int, error) {
	var (
		rows *sql.Rows
		err  error
	)

	query := `SELECT r.id, COALESCE(r.schedule_id,''), r.config_path, r.status, r.started_at, r.finished_at FROM runs r`
	countQ := `SELECT COUNT(*) FROM runs r`
	var clauses []string
	var args []interface{}

	if statusFilter != "" {
		clauses = append(clauses, `r.status = ?`)
		args = append(args, statusFilter)
	}
	if jobFilter != "" {
		clauses = append(clauses, `r.id IN (SELECT DISTINCT je.run_id FROM job_events je WHERE je.job_name = ?)`)
		args = append(args, jobFilter)
	}
	if clusterFilter != "" {
		clauses = append(clauses, `r.id IN (SELECT DISTINCT je.run_id FROM job_events je WHERE je.group_name = ?)`)
		args = append(args, clusterFilter)
	}
	if dateFilter != "" {
		clauses = append(clauses, `date(r.started_at) = ?`)
		args = append(args, dateFilter)
	}

	if len(clauses) > 0 {
		whereClause := " WHERE " + strings.Join(clauses, " AND ")
		query += whereClause
		countQ += whereClause
	}

	query += ` ORDER BY r.started_at DESC LIMIT ? OFFSET ?`
	countArgs := append([]interface{}{}, args...)
	args = append(args, limit, offset)

	rows, err = s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	var out []RunRecord
	for rows.Next() {
		var r RunRecord
		var finishedAt sql.NullTime
		if err := rows.Scan(&r.ID, &r.ScheduleID, &r.ConfigPath, &r.Status, &r.StartedAt, &finishedAt); err != nil {
			return nil, 0, err
		}
		if finishedAt.Valid {
			r.FinishedAt = &finishedAt.Time
		}
		out = append(out, r)
	}
	if rows.Err() != nil {
		return nil, 0, rows.Err()
	}

	var total int
	_ = s.db.QueryRowContext(ctx, countQ, countArgs...).Scan(&total)

	return out, total, nil
}

// ---------------------------------------------------------------------------
// Job event operations
// ---------------------------------------------------------------------------

// JobEventRecord holds a persisted job state change.
type JobEventRecord struct {
	ID         int64
	RunID      string
	JobName    string
	GroupName  string
	State      string
	DurationMs int64
	RecordedAt time.Time
}

// UpsertJobEvent inserts or replaces a job state record for a run.
func (s *Store) UpsertJobEvent(ctx context.Context, runID, jobName, groupName, state string, durationMs int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO job_events (run_id, job_name, group_name, state, duration_ms, recorded_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		runID, jobName, groupName, state, durationMs, time.Now(),
	)
	return err
}

// ListJobEvents returns all job events for a run.
func (s *Store) ListJobEvents(ctx context.Context, runID string) ([]JobEventRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, run_id, job_name, group_name, state, duration_ms, recorded_at
		 FROM job_events WHERE run_id = ? ORDER BY recorded_at ASC`, runID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []JobEventRecord
	for rows.Next() {
		var r JobEventRecord
		if err := rows.Scan(&r.ID, &r.RunID, &r.JobName, &r.GroupName, &r.State, &r.DurationMs, &r.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Log operations
// ---------------------------------------------------------------------------

// AppendLog persists a single log line to the database (async-safe).
func (s *Store) AppendLog(ctx context.Context, runID, jobName, stream, data string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO job_logs (run_id, job_name, stream, data, recorded_at) VALUES (?, ?, ?, ?, ?)`,
		runID, jobName, stream, data, time.Now(),
	)
	return err
}

// GetLogs returns all persisted log lines for a run+job.
func (s *Store) GetLogs(ctx context.Context, runID, jobName string) ([]LogRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT job_name, stream, data, recorded_at FROM job_logs
		 WHERE run_id = ? AND (? = '' OR job_name = ?)
		 ORDER BY recorded_at ASC`,
		runID, jobName, jobName,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LogRecord
	for rows.Next() {
		var r LogRecord
		if err := rows.Scan(&r.JobName, &r.Stream, &r.Data, &r.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LogRecord is a single persisted log line.
type LogRecord struct {
	JobName    string
	Stream     string
	Data       string
	RecordedAt time.Time
}

// ---------------------------------------------------------------------------
// Schedule operations
// ---------------------------------------------------------------------------

// ScheduleRecord holds a persisted schedule row.
type ScheduleRecord struct {
	ID          string
	Name        string
	ConfigPath  string
	TriggerType int // 0=adhoc, 1=onetime, 2=recurring
	CronExpr    string
	RunAt       *time.Time
	EnvJSON     string
	Enabled     bool
	CreatedAt   time.Time
}

// CreateSchedule inserts a new schedule.
func (s *Store) CreateSchedule(ctx context.Context, r ScheduleRecord) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO schedules (id, name, config_path, trigger_type, cron_expr, run_at, env_json, enabled)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.ConfigPath, r.TriggerType,
		nullString(r.CronExpr), nullTime(r.RunAt), r.EnvJSON, boolInt(r.Enabled),
	)
	return err
}

// UpdateSchedule modifies enabled state, cron expression, or run_at of a schedule.
func (s *Store) UpdateSchedule(ctx context.Context, id string, enabled bool, cronExpr string, runAt *time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE schedules SET enabled = ?, cron_expr = ?, run_at = ? WHERE id = ?`,
		boolInt(enabled), nullString(cronExpr), nullTime(runAt), id,
	)
	return err
}

// DeleteSchedule removes a schedule.
func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Unlink existing runs from this schedule to satisfy foreign key constraints
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET schedule_id = NULL WHERE schedule_id = ?`, id); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM schedules WHERE id = ?`, id); err != nil {
		return err
	}

	return tx.Commit()
}

// ListSchedules returns all schedules.
func (s *Store) ListSchedules(ctx context.Context) ([]ScheduleRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, config_path, trigger_type, COALESCE(cron_expr,''), run_at, env_json, enabled, created_at
		 FROM schedules ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ScheduleRecord
	for rows.Next() {
		var r ScheduleRecord
		var runAt sql.NullTime
		var enabledInt int
		if err := rows.Scan(&r.ID, &r.Name, &r.ConfigPath, &r.TriggerType, &r.CronExpr,
			&runAt, &r.EnvJSON, &enabledInt, &r.CreatedAt); err != nil {
			return nil, err
		}
		if runAt.Valid {
			r.RunAt = &runAt.Time
		}
		r.Enabled = enabledInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func nullString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// ClearHistory deletes all run logs, job events, and run records from the database.
func (s *Store) ClearHistory(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM job_logs"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM job_events"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM runs"); err != nil {
		return err
	}
	return tx.Commit()
}

func nullTime(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return *t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
