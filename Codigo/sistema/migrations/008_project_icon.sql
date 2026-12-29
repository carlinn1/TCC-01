-- 008_project_icon.sql
-- Persists optional custom project icon (PNG/JPEG/WebP data URL <= 1 MB) in PostgreSQL 16
-- so all project members see the same icon across server restarts.

ALTER TABLE projects
  ADD COLUMN IF NOT EXISTS icon_data_url TEXT NOT NULL DEFAULT '';
