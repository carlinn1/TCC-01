package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
)

// AnchorRecord represents a persisted Ed25519 external anchor row.
type AnchorRecord struct {
	AnchorID    string    `json:"anchor_id"`
	ProjectID   string    `json:"project_id"`
	Seq         int64     `json:"seq"`
	HeadHash    string    `json:"head_hash"`
	AnchoredAt  time.Time `json:"anchored_at"`
	AuthScheme  string    `json:"auth_scheme"`
	Signature   string    `json:"signature"`
	ExternalURI string    `json:"external_uri"`
}

// ProjectEventRecord represents a sanitized GitHub/CI event in project_events.
type ProjectEventRecord struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	DeliveryID  string    `json:"delivery_id"`
	EventType   string    `json:"event_type"`
	PayloadMeta string    `json:"payload_meta"`
	ObservedAt  time.Time `json:"observed_at"`
}

// AuditLogQuery groups pagination parameters for ListAuditLogs (R15).
type AuditLogQuery struct {
	ProjectID string
	Limit     int
	Offset    int
}

// AuditLogInput groups fields for InsertAuditLog (R15).
type AuditLogInput struct {
	ProjectID        string
	ActorID          string
	ActionType       string
	PayloadCanonical string
}

const (
	sqlInsertWorkspaceAuditLog = `
INSERT INTO audit_logs (project_id, actor_id, action_type, payload_canonical)
VALUES ($1, $2, $3, $4)`

	sqlInsertProjectEvent = `
INSERT INTO project_events (id, project_id, delivery_id, event_type, payload_meta, observed_at)
VALUES ($1, $2, $3, $4, $5::jsonb, $6)
ON CONFLICT (delivery_id) DO NOTHING`

	sqlListProjectEvents = `
SELECT id, project_id, delivery_id, event_type, payload_meta::text, observed_at
  FROM project_events
 WHERE project_id = $1
 ORDER BY observed_at DESC
 LIMIT 50`

	sqlListAuditLogs = `
SELECT project_id, seq, created_at, actor_id, action_type, payload_canonical, prev_hash, hash
  FROM audit_logs
 WHERE project_id = $1
 ORDER BY seq DESC
 LIMIT $2 OFFSET $3`

	sqlListAuditAnchors = `
SELECT anchor_id, project_id, seq, head_hash, anchored_at, auth_scheme, signature, external_uri
  FROM audit_anchors
 WHERE project_id = $1
 ORDER BY seq DESC
 LIMIT 20`
)

// ListAuditLogs returns paginated immutable SHA-256 audit records for a project.
func (r *PostgresRepository) ListAuditLogs(ctx context.Context, q AuditLogQuery) ([]audit.LogEntry, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAuditLogs, q.ProjectID, q.Limit, q.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]audit.LogEntry, 0)
	for rows.Next() {
		var e audit.LogEntry
		if err := rows.Scan(&e.ProjectID, &e.Seq, &e.Timestamp, &e.ActorID, &e.ActionType, &e.PayloadCanonical, &e.PrevHash, &e.Hash); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, ignoreNoRows(rows.Err())
}

// ListAuditAnchors returns recent Ed25519 external anchors for a project.
func (r *PostgresRepository) ListAuditAnchors(ctx context.Context, projectID string) ([]AnchorRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAuditAnchors, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AnchorRecord, 0)
	for rows.Next() {
		var a AnchorRecord
		if err := rows.Scan(&a.AnchorID, &a.ProjectID, &a.Seq, &a.HeadHash, &a.AnchoredAt, &a.AuthScheme, &a.Signature, &a.ExternalURI); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, ignoreNoRows(rows.Err())
}

// InsertAuditLog inserts an immutable audit row; PostgreSQL 16 BEFORE INSERT trigger chains prev_hash and SHA-256 hash.
func (r *PostgresRepository) InsertAuditLog(ctx context.Context, in AuditLogInput) error {
	_, err := r.db.ExecContext(ctx, sqlInsertWorkspaceAuditLog, in.ProjectID, in.ActorID, in.ActionType, in.PayloadCanonical)
	return err
}

// InsertProjectEvent persists a sanitized idempotent event in project_events.
func (r *PostgresRepository) InsertProjectEvent(ctx context.Context, ev ProjectEventRecord) error {
	_, err := r.InsertProjectEventIfNew(ctx, ev)
	return err
}

// InsertProjectEventIfNew inserts an event idempotently by delivery_id, returning inserted=false on conflict (GF-07).
func (r *PostgresRepository) InsertProjectEventIfNew(ctx context.Context, ev ProjectEventRecord) (bool, error) {
	res, err := r.db.ExecContext(ctx, sqlInsertProjectEvent, ev.ID, ev.ProjectID, ev.DeliveryID, ev.EventType, ev.PayloadMeta, ev.ObservedAt)
	if err != nil {
		return false, err
	}
	if res == nil {
		return true, nil
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ListProjectEvents returns recent sanitized GitHub/CI events for a project.
func (r *PostgresRepository) ListProjectEvents(ctx context.Context, projectID string) ([]ProjectEventRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListProjectEvents, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectEventRecord, 0)
	for rows.Next() {
		var ev ProjectEventRecord
		if err := rows.Scan(&ev.ID, &ev.ProjectID, &ev.DeliveryID, &ev.EventType, &ev.PayloadMeta, &ev.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, ignoreNoRows(rows.Err())
}

func ignoreNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
