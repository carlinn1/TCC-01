-- Onda M22 (Issue #30): soft-delete de projetos preservando imutabilidade de audit_logs (ON DELETE RESTRICT)
ALTER TABLE projects ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_projects_active ON projects (archived_at) WHERE archived_at IS NULL;
