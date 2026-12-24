-- Onda M1 — Usuários, Membros de Projeto (RBAC por Projeto) e Integração GitHub
-- Idempotente (IF NOT EXISTS) | Incorpora GF-03 e GF-08 do 1º Portão Goldfish.

CREATE TABLE IF NOT EXISTS users (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name            TEXT NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    email           TEXT NOT NULL CHECK (email = lower(btrim(email)) AND char_length(email) BETWEEN 3 AND 254),
    password_hash   TEXT NOT NULL,
    role            TEXT NOT NULL DEFAULT 'MANAGER'
                    CHECK (role IN ('MANAGER', 'DEVELOPER', 'AUDITOR')),
    avatar_data_url TEXT CHECK (avatar_data_url IS NULL OR char_length(avatar_data_url) <= 1450000),
    github_username TEXT NOT NULL DEFAULT '' CHECK (char_length(github_username) <= 39),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_lower ON users (lower(email));

CREATE TABLE IF NOT EXISTS project_members (
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('MANAGER', 'DEVELOPER', 'AUDITOR')),
    invited_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_project_members_user_id ON project_members (user_id);

CREATE TABLE IF NOT EXISTS project_github_integrations (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id         UUID NOT NULL UNIQUE REFERENCES projects(id) ON DELETE CASCADE,
    repo_owner         TEXT NOT NULL CHECK (char_length(repo_owner) BETWEEN 1 AND 100),
    repo_name          TEXT NOT NULL CHECK (char_length(repo_name) BETWEEN 1 AND 100),
    webhook_secret_enc TEXT NOT NULL DEFAULT '',
    access_token_enc   TEXT NOT NULL DEFAULT '',
    last_sync_at       TIMESTAMPTZ,
    sync_status        TEXT NOT NULL DEFAULT 'PENDING'
                       CHECK (sync_status IN ('PENDING', 'SYNCED', 'SYNCING', 'ERROR')),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

GRANT SELECT, INSERT, UPDATE, DELETE ON
    users, project_members, project_github_integrations
    TO gdg_app;
