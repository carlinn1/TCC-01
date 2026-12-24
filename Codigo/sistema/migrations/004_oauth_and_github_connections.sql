-- Onda M7: OAuth 2.0 (GitHub + Google) e conexão GitHub criptografada por usuário (GF-03).
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS google_sub TEXT,
    ADD COLUMN IF NOT EXISTS github_id TEXT,
    ADD COLUMN IF NOT EXISTS github_token_encrypted TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_google_sub
    ON users (google_sub)
    WHERE google_sub IS NOT NULL AND google_sub <> '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_github_id
    ON users (github_id)
    WHERE github_id IS NOT NULL AND github_id <> '';
