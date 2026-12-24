package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/audit"
	"github.com/carlinn1/tcc-sistema/internal/domain"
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

const (
	sqlListProjectsByUser = `
SELECT p.id, p.name, p.target_days, p.state_version, p.baseline_version, p.c_rev, p.lambda
  FROM projects p
  JOIN project_members pm ON pm.project_id = p.id
 WHERE pm.user_id = $1
 ORDER BY p.created_at DESC`

	sqlListDependencies = `
SELECT project_id, pred_id, succ_id
  FROM dependencies
 WHERE project_id = $1`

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

// ListProjectsByUser returns only projects where userID is a member (anti-IDOR).
func (r *PostgresRepository) ListProjectsByUser(ctx context.Context, userID string) ([]domain.Project, error) {
	rows, err := r.db.QueryContext(ctx, sqlListProjectsByUser, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Project, 0)
	for rows.Next() {
		var p domain.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.TargetDays, &p.StateVersion, &p.BaselineVersion, &p.CRev, &p.Lambda); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, ignoreNoRows(rows.Err())
}

// ListDependencies returns all FS edges for a single project.
func (r *PostgresRepository) ListDependencies(ctx context.Context, projectID string) ([]domain.Dependency, error) {
	rows, err := r.db.QueryContext(ctx, sqlListDependencies, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Dependency, 0)
	for rows.Next() {
		var d domain.Dependency
		if err := rows.Scan(&d.ProjectID, &d.PredID, &d.SuccID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, ignoreNoRows(rows.Err())
}

// ListAuditLogs returns paginated immutable SHA-256 audit records for a project.
func (r *PostgresRepository) ListAuditLogs(ctx context.Context, projectID string, limit, offset int) ([]audit.LogEntry, error) {
	rows, err := r.db.QueryContext(ctx, sqlListAuditLogs, projectID, limit, offset)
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

func ignoreNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
