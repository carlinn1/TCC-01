package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
)

// NotificationRecord mirrors project_notifications rows in PostgreSQL 16.
type NotificationRecord struct {
	ID            string
	ProjectID     string
	ProjectName   string
	Repository    string
	RecipientID   string
	InvitedByID   string
	InvitedByName string
	Role          auth.Role
	Status        string
	CreatedAt     time.Time
	RespondedAt   *time.Time
}

const (
	sqlFindPendingNotification = `
SELECT id
  FROM project_notifications
 WHERE project_id = $1
   AND recipient_id = $2
   AND status = 'PENDING'
 ORDER BY created_at DESC
 LIMIT 1`

	sqlRefreshPendingNotification = `
UPDATE project_notifications
   SET role = $2,
       invited_by = $3,
       repository = $4,
       project_name = $5,
       created_at = $6
 WHERE id = $1`

	sqlUpsertNotification = `
INSERT INTO project_notifications (id, project_id, recipient_id, invited_by, repository, project_name, role, status, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (id) DO UPDATE SET role = EXCLUDED.role, invited_by = EXCLUDED.invited_by, created_at = EXCLUDED.created_at`

	sqlListNotificationsByRecipient = `
SELECT n.id, n.project_id, n.project_name, n.repository, n.recipient_id, n.invited_by, u.name, n.role, n.status, n.created_at, n.responded_at
  FROM project_notifications n
  JOIN users u ON u.id = n.invited_by
 WHERE n.recipient_id = $1
 ORDER BY n.created_at DESC
 LIMIT 50`

	sqlListNotificationsByProject = `
SELECT n.id, n.project_id, n.project_name, n.repository, n.recipient_id, n.invited_by, u.name, n.role, n.status, n.created_at, n.responded_at
  FROM project_notifications n
  JOIN users u ON u.id = n.invited_by
 WHERE n.project_id = $1
 ORDER BY n.created_at DESC
 LIMIT 100`

	sqlUpdateNotificationStatus = `
UPDATE project_notifications
   SET status = $2,
       responded_at = $3
 WHERE id = $1`

	sqlDeleteNotification = `
DELETE FROM project_notifications
 WHERE id = $1
   AND recipient_id = $2`
)

const sqlNotificationLock = `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2, 0))`

// UpsertNotification deduplicates PENDING invites atomically per (project_id, recipient_id) and returns the persisted ID.
func (r *PostgresRepository) UpsertNotification(ctx context.Context, n NotificationRecord) (string, error) {
	persistedID := n.ID
	err := runInTx(ctx, r.db, func(tx DBExecutor) error {
		if n.Status == "PENDING" {
			if _, lockErr := tx.ExecContext(ctx, sqlNotificationLock, n.ProjectID, n.RecipientID); lockErr != nil {
				return lockErr
			}
			var existingID string
			qErr := tx.QueryRowContext(ctx, sqlFindPendingNotification, n.ProjectID, n.RecipientID).Scan(&existingID)
			if qErr == nil && existingID != "" {
				persistedID = existingID
				_, updErr := tx.ExecContext(ctx, sqlRefreshPendingNotification, existingID, n.Role, n.InvitedByID, n.Repository, n.ProjectName, n.CreatedAt)
				return updErr
			}
			if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
				return qErr
			}
		}
		_, insErr := tx.ExecContext(ctx, sqlUpsertNotification, n.ID, n.ProjectID, n.RecipientID, n.InvitedByID, n.Repository, n.ProjectName, n.Role, n.Status, n.CreatedAt)
		return insErr
	})
	if err != nil {
		return "", err
	}
	return persistedID, nil
}

// ListNotificationsByRecipient returns notifications belonging exclusively to recipientID (anti-IDOR).
func (r *PostgresRepository) ListNotificationsByRecipient(ctx context.Context, recipientID string) ([]NotificationRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListNotificationsByRecipient, recipientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotifications(rows)
}

// ListNotificationsByProject returns invitations sent for a specific project.
func (r *PostgresRepository) ListNotificationsByProject(ctx context.Context, projectID string) ([]NotificationRecord, error) {
	rows, err := r.db.QueryContext(ctx, sqlListNotificationsByProject, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotifications(rows)
}

// NotificationStatusUpdate groups fields for UpdateNotificationStatus (R15).
type NotificationStatusUpdate struct {
	ID          string
	Status      string
	RespondedAt time.Time
}

// UpdateNotificationStatus updates the status and response timestamp of a notification.
func (r *PostgresRepository) UpdateNotificationStatus(ctx context.Context, up NotificationStatusUpdate) error {
	_, err := r.db.ExecContext(ctx, sqlUpdateNotificationStatus, up.ID, up.Status, up.RespondedAt)
	return err
}

// DeleteNotification removes a notification owned by recipientID (anti-IDOR).
func (r *PostgresRepository) DeleteNotification(ctx context.Context, id, recipientID string) error {
	_, err := r.db.ExecContext(ctx, sqlDeleteNotification, id, recipientID)
	return err
}

func scanNotifications(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]NotificationRecord, error) {
	out := make([]NotificationRecord, 0)
	for rows.Next() {
		var n NotificationRecord
		var roleStr string
		if err := rows.Scan(&n.ID, &n.ProjectID, &n.ProjectName, &n.Repository, &n.RecipientID, &n.InvitedByID, &n.InvitedByName, &roleStr, &n.Status, &n.CreatedAt, &n.RespondedAt); err != nil {
			return nil, err
		}
		n.Role = auth.Role(roleStr)
		out = append(out, n)
	}
	return out, ignoreNoRows(rows.Err())
}
