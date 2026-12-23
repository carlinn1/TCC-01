-- Onda 1 (Pacote E02) — Triggers de Cadeia SHA-256, Imutabilidade e Papéis
-- Incorpora GF-01 (hashtextextended), GF-02 (pgcrypto + UTC fixo), GF-03 (gdg-audit-v1) e GF-05 (TRUNCATE + ownership).

-- 1. Trigger BEFORE INSERT para serializar inserções por projeto e calcular H_k
CREATE OR REPLACE FUNCTION fn_audit_logs_chain_insert()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    v_prev_hash CHAR(64);
    v_prev_seq  BIGINT;
    v_ts_utc    TEXT;
    v_preimage  TEXT;
BEGIN
    -- GF-01: lock transacional determinístico de 64 bits derivado do UUID do projeto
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

    -- GF-02 & GF-03: formato idêntico ao Go (internal/audit/chain.go)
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

CREATE TRIGGER trg_audit_logs_chain_insert
BEFORE INSERT ON audit_logs
FOR EACH ROW
EXECUTE FUNCTION fn_audit_logs_chain_insert();

-- 2. Trigger bloqueando UPDATE, DELETE e TRUNCATE em audit_logs e audit_anchors (GF-05)
CREATE OR REPLACE FUNCTION fn_audit_immutable_guard()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'audit tables are append-only: % on % is forbidden', TG_OP, TG_TABLE_NAME;
END;
$$;

CREATE TRIGGER trg_audit_logs_no_mutate
BEFORE UPDATE OR DELETE ON audit_logs
FOR EACH ROW
EXECUTE FUNCTION fn_audit_immutable_guard();

CREATE TRIGGER trg_audit_logs_no_truncate
BEFORE TRUNCATE ON audit_logs
FOR EACH STATEMENT
EXECUTE FUNCTION fn_audit_immutable_guard();

CREATE TRIGGER trg_audit_anchors_no_mutate
BEFORE UPDATE OR DELETE ON audit_anchors
FOR EACH ROW
EXECUTE FUNCTION fn_audit_immutable_guard();

CREATE TRIGGER trg_audit_anchors_no_truncate
BEFORE TRUNCATE ON audit_anchors
FOR EACH STATEMENT
EXECUTE FUNCTION fn_audit_immutable_guard();

-- 3. Papel da aplicação sem ownership e sem UPDATE/DELETE/TRUNCATE em auditoria (GF-05)
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gdg_app') THEN
        CREATE ROLE gdg_app NOLOGIN;
    END IF;
END;
$$;

GRANT USAGE ON SCHEMA public TO gdg_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON
    projects, tasks, dependencies, project_events, risks,
    draft_risks, simulation_jobs, simulation_scenarios, ai_proposals
    TO gdg_app;

REVOKE UPDATE, DELETE, TRUNCATE ON audit_logs, audit_anchors FROM PUBLIC, gdg_app;
GRANT SELECT, INSERT ON audit_logs, audit_anchors TO gdg_app;
GRANT USAGE, SELECT ON SEQUENCE audit_logs_id_seq TO gdg_app;
