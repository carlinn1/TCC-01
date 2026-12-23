-- Onda 1 (Pacote E02) — Esquema Relacional do Gêmeo Digital Governado (11 Tabelas)
-- PostgreSQL 16 | Incorpora GF-02, GF-03 e GF-04 do 1º Portão Goldfish.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- 1. projects
CREATE TABLE projects (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name             TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
    target_days      DOUBLE PRECISION NOT NULL CHECK (target_days > 0),
    state_version    BIGINT NOT NULL DEFAULT 1 CHECK (state_version >= 1),
    baseline_version BIGINT NOT NULL DEFAULT 1 CHECK (baseline_version >= 1),
    c_rev            DOUBLE PRECISION NOT NULL DEFAULT 0.80 CHECK (c_rev >= 0.50 AND c_rev <= 0.95),
    lambda           DOUBLE PRECISION NOT NULL DEFAULT 4.0 CHECK (lambda > 0),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 2. tasks
CREATE TABLE tasks (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id      UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    external_key    TEXT NOT NULL,
    title_sanitized TEXT NOT NULL CHECK (char_length(title_sanitized) <= 120),
    t_o             DOUBLE PRECISION NOT NULL,
    t_m             DOUBLE PRECISION NOT NULL,
    t_p             DOUBLE PRECISION NOT NULL,
    progress_c      DOUBLE PRECISION NOT NULL DEFAULT 0.0 CHECK (progress_c >= 0.0 AND progress_c <= 1.0),
    status          TEXT NOT NULL DEFAULT 'TODO'
                    CHECK (status IN ('TODO', 'IN_PROGRESS', 'IN_REVIEW', 'DONE', 'CANCELLED')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (t_o > 0 AND t_o <= t_m AND t_m <= t_p),
    UNIQUE (project_id, external_key),
    UNIQUE (id, project_id)
);

-- 3. dependencies (FK composta impede arestas cross-project — GF-04)
CREATE TABLE dependencies (
    project_id UUID NOT NULL,
    pred_id    UUID NOT NULL,
    succ_id    UUID NOT NULL,
    PRIMARY KEY (pred_id, succ_id),
    CHECK (pred_id <> succ_id),
    FOREIGN KEY (pred_id, project_id) REFERENCES tasks(id, project_id) ON DELETE CASCADE,
    FOREIGN KEY (succ_id, project_id) REFERENCES tasks(id, project_id) ON DELETE CASCADE
);

-- 4. project_events (idempotência por delivery_id)
CREATE TABLE project_events (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id      UUID REFERENCES tasks(id) ON DELETE SET NULL,
    delivery_id  TEXT NOT NULL UNIQUE,
    event_type   TEXT NOT NULL,
    payload_meta JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. risks
CREATE TABLE risks (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id           UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    prob_p            DOUBLE PRECISION NOT NULL CHECK (prob_p >= 0.0 AND prob_p <= 1.0),
    impact_days       DOUBLE PRECISION NOT NULL CHECK (impact_days >= 0.0),
    is_active         BOOLEAN NOT NULL DEFAULT TRUE,
    evidence_event_id UUID REFERENCES project_events(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 6. draft_risks (quarentena Categoria 1; peso zero no simulador)
CREATE TABLE draft_risks (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id         UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id            UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    base_state_version BIGINT NOT NULL CHECK (base_state_version >= 1),
    description_plain  TEXT NOT NULL CHECK (char_length(description_plain) <= 280),
    prob_p             DOUBLE PRECISION NOT NULL CHECK (prob_p >= 0.0 AND prob_p <= 1.0),
    impact_days        DOUBLE PRECISION NOT NULL CHECK (impact_days >= 0.0),
    status             TEXT NOT NULL DEFAULT 'DRAFT'
                       CHECK (status IN ('DRAFT', 'PROMOTED', 'EXPIRED', 'REJECTED')),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_draft_risks_quota ON draft_risks (project_id, base_state_version) WHERE status = 'DRAFT';

-- 7. simulation_jobs (fila concorrente FOR UPDATE SKIP LOCKED)
CREATE TABLE simulation_jobs (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id         UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    base_state_version BIGINT NOT NULL CHECK (base_state_version >= 1),
    seed               BIGINT NOT NULL,
    iterations         INTEGER NOT NULL DEFAULT 10000 CHECK (iterations > 0),
    status             TEXT NOT NULL DEFAULT 'QUEUED'
                       CHECK (status IN ('QUEUED', 'RUNNING', 'COMPLETED', 'FAILED')),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at         TIMESTAMPTZ,
    finished_at        TIMESTAMPTZ
);
CREATE INDEX idx_simulation_jobs_queue ON simulation_jobs (status, created_at) WHERE status = 'QUEUED';

-- 8. simulation_scenarios
CREATE TABLE simulation_scenarios (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id             UUID NOT NULL REFERENCES simulation_jobs(id) ON DELETE CASCADE,
    project_id         UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    scenario_label     TEXT NOT NULL CHECK (scenario_label IN ('BASELINE', 'WHAT_IF')),
    base_state_version BIGINT NOT NULL CHECK (base_state_version >= 1),
    is_stale           BOOLEAN NOT NULL DEFAULT FALSE,
    t_cpm              DOUBLE PRECISION NOT NULL,
    mean_f             DOUBLE PRECISION NOT NULL,
    p50                DOUBLE PRECISION NOT NULL,
    p85                DOUBLE PRECISION NOT NULL,
    p95                DOUBLE PRECISION NOT NULL,
    crit_indices       JSONB NOT NULL DEFAULT '{}'::jsonb,
    delta_mean_f       DOUBLE PRECISION,
    delta_p85          DOUBLE PRECISION,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 9. ai_proposals
CREATE TABLE ai_proposals (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    scenario_id             UUID NOT NULL REFERENCES simulation_scenarios(id) ON DELETE CASCADE,
    action_type             TEXT NOT NULL,
    category                SMALLINT NOT NULL CHECK (category IN (1, 2)),
    base_state_version      BIGINT NOT NULL CHECK (base_state_version >= 1),
    proposed_diff           JSONB NOT NULL,
    raw_rationale_unverified TEXT NOT NULL DEFAULT '',
    verifier_passed         BOOLEAN NOT NULL DEFAULT FALSE,
    status                  TEXT NOT NULL DEFAULT 'PENDING_APPROVAL'
                            CHECK (status IN ('PENDING_APPROVAL', 'APPROVED', 'REJECTED', 'STALE', 'EXPIRED')),
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at              TIMESTAMPTZ
);

-- 10. audit_logs (cadeia SHA-256 por projeto com seq monotônico — GF-02, GF-03, GF-04)
CREATE TABLE audit_logs (
    id                BIGSERIAL PRIMARY KEY,
    project_id        UUID NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    seq               BIGINT NOT NULL CHECK (seq >= 1),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_id          TEXT NOT NULL,
    action_type       TEXT NOT NULL,
    payload_canonical TEXT NOT NULL,
    prev_hash         CHAR(64) NOT NULL CHECK (prev_hash ~ '^[0-9a-f]{64}$'),
    hash              CHAR(64) NOT NULL CHECK (hash ~ '^[0-9a-f]{64}$'),
    UNIQUE (project_id, seq),
    UNIQUE (project_id, prev_hash)
);

-- 11. audit_anchors (ancoragem externa exclusiva Ed25519 — GF-04)
CREATE TABLE audit_anchors (
    anchor_id    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE RESTRICT,
    log_id       BIGINT NOT NULL REFERENCES audit_logs(id) ON DELETE RESTRICT,
    seq          BIGINT NOT NULL CHECK (seq >= 1),
    head_hash    CHAR(64) NOT NULL CHECK (head_hash ~ '^[0-9a-f]{64}$'),
    anchored_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    auth_scheme  TEXT NOT NULL DEFAULT 'ED25519' CHECK (auth_scheme = 'ED25519'),
    signature    TEXT NOT NULL CHECK (signature ~ '^[0-9a-f]{128}$'),
    external_uri TEXT NOT NULL
);
