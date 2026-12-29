-- Onda M23 (Issue #31): notificações e convites de projeto para colaboradores GitHub conectados ao Tática
CREATE TABLE IF NOT EXISTS project_notifications (
    id           UUID PRIMARY KEY,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    recipient_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    invited_by   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repository   TEXT NOT NULL,
    project_name TEXT NOT NULL,
    role         TEXT NOT NULL CHECK (role IN ('MANAGER', 'DEVELOPER', 'AUDITOR')),
    status       TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'ACCEPTED', 'DECLINED')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    responded_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_project_notifications_recipient ON project_notifications (recipient_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_project_notifications_project ON project_notifications (project_id, recipient_id);
