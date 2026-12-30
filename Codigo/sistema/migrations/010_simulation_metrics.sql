-- 010_simulation_metrics.sql
-- Issue #6 (GF-01 Opção B): adiciona colunas opcionais/default em simulation_jobs e
-- simulation_scenarios, heartbeat_at para reclaim sem sobrescrever started_at, dedup atômico
-- via índice único parcial e UNIQUE (job_id, scenario_label) anti-duplicata no reclaim.
-- Mantém exatamente as 19 tabelas de domínio (zero nova tabela). DDL 100% idempotente.

-- 1. simulation_jobs: correlation_rho, attempt_count, error_message, heartbeat_at + dedup parcial
ALTER TABLE simulation_jobs
  ADD COLUMN IF NOT EXISTS correlation_rho DOUBLE PRECISION NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS attempt_count   INTEGER NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS error_message   TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS heartbeat_at    TIMESTAMPTZ;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'chk_simulation_jobs_corr_rho'
       AND conrelid = 'simulation_jobs'::regclass
  ) THEN
    ALTER TABLE simulation_jobs
      ADD CONSTRAINT chk_simulation_jobs_corr_rho
      CHECK (correlation_rho >= 0.0 AND correlation_rho < 1.0);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'chk_simulation_jobs_attempt_count'
       AND conrelid = 'simulation_jobs'::regclass
  ) THEN
    ALTER TABLE simulation_jobs
      ADD CONSTRAINT chk_simulation_jobs_attempt_count
      CHECK (attempt_count >= 0);
  END IF;
END;
$$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_simulation_jobs_active_dedup
  ON simulation_jobs (project_id, base_state_version)
  WHERE status IN ('QUEUED', 'RUNNING');

-- 2. simulation_scenarios: prob_target, mcse_mean, correlation_rho, distribution (bins compactos)
ALTER TABLE simulation_scenarios
  ADD COLUMN IF NOT EXISTS prob_target     DOUBLE PRECISION NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS mcse_mean       DOUBLE PRECISION NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS correlation_rho DOUBLE PRECISION NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS distribution    JSONB NOT NULL DEFAULT '[]'::jsonb;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'uq_simulation_scenarios_job_label'
       AND conrelid = 'simulation_scenarios'::regclass
  ) THEN
    ALTER TABLE simulation_scenarios
      ADD CONSTRAINT uq_simulation_scenarios_job_label
      UNIQUE (job_id, scenario_label);
  END IF;
END;
$$;
