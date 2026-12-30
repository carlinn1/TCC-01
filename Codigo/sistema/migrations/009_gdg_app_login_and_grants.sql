-- 009_gdg_app_login_and_grants.sql
-- Issue #4: Separação real de privilégios (gdg_migrator/owner vs. gdg_app_login IN ROLE gdg_app),
-- grants completos nas 19 tabelas de domínio e sequences, hardening SECURITY DEFINER do trigger
-- BEFORE INSERT de audit_logs e bloqueio da tabela técnica schema_migrations.
-- Idempotente e SEM senha hardcoded (a senha é aplicada pelo cmd/migrate via APP_DB_PASSWORD).

-- 1. Hardening do trigger da cadeia SHA-256: SELECT ... FOR UPDATE em audit_logs exige privilégio UPDATE
--    em PostgreSQL 16; SECURITY DEFINER com search_path fixo permite INSERT sob gdg_app sem conceder UPDATE.
CREATE OR REPLACE FUNCTION fn_audit_logs_chain_insert()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = public, pg_temp
AS $$
DECLARE
    v_prev_hash CHAR(64);
    v_prev_seq  BIGINT;
    v_ts_utc    TEXT;
    v_preimage  TEXT;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(NEW.project_id::text, 0));

    SELECT hash, seq
      INTO v_prev_hash, v_prev_seq
      FROM audit_logs
     WHERE project_id = NEW.project_id
     ORDER BY seq DESC
     LIMIT 1
       FOR UPDATE;

    IF NOT FOUND THEN
        NEW.prev_hash := repeat('0', 64);
        NEW.seq       := 1;
    ELSE
        NEW.prev_hash := v_prev_hash;
        NEW.seq       := v_prev_seq + 1;
    END IF;

    IF NEW.created_at IS NULL THEN
        NEW.created_at := now();
    END IF;

    v_ts_utc := to_char(NEW.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"');
    v_preimage := 'gdg-audit-v1|'
        || NEW.project_id::text || '|'
        || NEW.seq::text || '|'
        || v_ts_utc || '|'
        || NEW.actor_id || '|'
        || NEW.action_type || '|'
        || NEW.payload_canonical || '|'
        || NEW.prev_hash;

    NEW.hash := encode(digest(v_preimage, 'sha256'), 'hex');
    RETURN NEW;
END;
$$;

REVOKE ALL ON FUNCTION fn_audit_logs_chain_insert() FROM PUBLIC;

-- 2. Garantir papel de grupo gdg_app e papel de login restrito gdg_app_login (sem senha literal).
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gdg_app') THEN
        CREATE ROLE gdg_app NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gdg_app_login') THEN
        CREATE ROLE gdg_app_login LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION IN ROLE gdg_app;
    ELSE
        ALTER ROLE gdg_app_login LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
        GRANT gdg_app TO gdg_app_login;
    END IF;
END;
$$;

-- 3. Grants explícitos nas 17 tabelas de domínio mutáveis (incl. 006 e 007 + triggers SECURITY INVOKER da 007).
GRANT USAGE ON SCHEMA public TO gdg_app;

GRANT SELECT, INSERT, UPDATE, DELETE ON
    projects, tasks, dependencies, project_events, risks,
    draft_risks, simulation_jobs, simulation_scenarios, ai_proposals,
    users, project_members, project_github_integrations,
    project_notifications,
    github_pull_requests, github_commits, ci_runs, github_sync_cursors
    TO gdg_app;

-- 4. Imutabilidade estrita nas 2 tabelas de auditoria (RNF03 / CA2).
REVOKE ALL ON audit_logs, audit_anchors FROM PUBLIC, gdg_app, gdg_app_login;
GRANT SELECT, INSERT ON audit_logs, audit_anchors TO gdg_app;

-- 5. Acesso a todas as sequences públicas (audit_logs_id_seq e eventuais SERIAL/BIGSERIAL futuras).
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO gdg_app;

-- 6. Bloquear completamente a tabela técnica de controle do runner para o runtime (se já criada).
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = 'schema_migrations') THEN
        REVOKE ALL ON TABLE schema_migrations FROM PUBLIC, gdg_app, gdg_app_login;
    END IF;
END;
$$;
