# Arquitetura — Gêmeo Digital Governado (TCC 2)

> **Fonte de Verdade:** Capítulo 4 de [Docs/monografia/Main.tex](monografia/Main.tex).  
> **Diretório do Sistema Integrado:** `Codigo/sistema/` (reaproveitando o núcleo matemático verificado em `Codigo/poc-engine/`).

---

## 1. Visão em 3 Processos e 2 Sub-redes Docker

```mermaid
flowchart LR
    GH["GitHub / CI Webhooks\n(HMAC-SHA256)"] --> Core["Core PM Service (Go)\nDual-homed • RBAC • Fail-Closed"]
    Core <-->|"ACID + audit_logs + Ed25519"| PG[("PostgreSQL 16\nSKIP LOCKED + SHA-256")]
    PG <-->|"Fila de Jobs"| Worker["Simulation Worker (Go)\nCPM + MC + Cópula + CRN"]
    Core <-->|"Allowlist JSON Sanitizada\n(Sem driver/rota SQL)"| AI["AI Agent Service (Go)\n(ai-isolated-net)"]
    AI <-->|"TLS via Proxy Egresso"| LLM["LLM Runtime (Llama-3 / Gemini 2.5 Flash)\ntemperature = 0.0"]
    Core -->|"JSON/HTML CSP Estrita\nCartão Mínimo Cat. 2"| UI["Interface Web Mínima\nAprovação Humana"]
```

### Isolamento de Sub-redes
1. **`core-net` (interna):** Conecta exclusivamente `Core PM Service` (*dual-homed*), `PostgreSQL 16` e `Simulation Worker`. Nenhum serviço de IA possui interface ou rota para esta rede.
2. **`ai-isolated-net` (isolada):** Conecta apenas a interface secundária do `Core PM Service` ao `AI Agent Service`. O binário do `AI Agent Service` **não importa drivers SQL** (`libpq`/`pgx`), não recebe credenciais de banco e tem egresso restrito via proxy TLS ao runtime LLM autorizado.

---

## 2. Fluxo Operacional em 8 Etapas

1. **Ingestão:** Webhook assinado (HMAC-SHA256) chega ao `Core PM Service` → valida assinatura, idempotência (`delivery_id`) e *debounce* de 30 s.
2. **Persistência & Enfileiramento:** `Core` atualiza a tarefa no PostgreSQL, incrementa `state_version` e insere job em `simulation_jobs`.
3. **Simulação Concorrente:** `Simulation Worker` adquire job via `SELECT ... FOR UPDATE SKIP LOCKED` e executa CPM + 10.000 iterações Monte Carlo.
4. **Alertas Determinísticos:** Resultados ($P_{50}, P_{85}, P_{95}, \mathrm{IC}_i$) são gravados; `Core` valida `base_state_version` e dispara alertas `RF12` se $P_{85} > \text{meta}$ ou $\mathrm{IC}_i > \text{limiar}$.
5. **Acionamento Condicional da IA:** Sob gatilho de relevância ($|\Delta P_{85}| \ge 0{,}5$ d.u., $|\Delta\mathrm{IC}_i| \ge 10$ p.p., `CI_FAILURE`/`PR_ABANDONED` ou pedido manual), `Core` monta e envia a *allowlist* sanitizada (5 estágios) ao `AI Agent Service`.
6. **Contenção *Fail-Closed*:** `Core` valida JSON Schema (`additionalProperties: false`), executa o verificador numérico ($\pm 0{,}05$ / $\pm 0{,}01$) e classifica em Cat. 1, Cat. 2 ou `REJECTED`.
7. **Pré-visualização CRN:** Ações Cat. 2 retidas recebem recálculo pareado CRN ($\Delta P_{50}, \Delta P_{85}, \Delta P_{95}, \Delta\mathrm{IC}_i$) e são exibidas no cartão mínimo de aprovação (sob CSP estrita).
8. **Deliberação e Auditoria:** Gerente aprova ou rejeita (com verificação otimista de `base_state_version`); `Core` persiste decisão e encadeia registro SHA-256 em `audit_logs` + âncora Ed25519.

---

## 3. Esquema Relacional (PostgreSQL 16 — 11 Tabelas)

| Camada | Tabela | Chaves & Invariantes Críticos |
| :--- | :--- | :--- |
| **Planejamento** | `projects` | PK `id` (UUID); `target_days > 0`, `state_version >= 1` monotônico, `baseline_version`, `c_rev` $\in [0{,}5; 0{,}95]$ (padrão `0.80`), `lambda > 0` (`4.0`). |
| **Planejamento** | `tasks` | PK `id`, FK `project_id`; `external_key`, `title_sanitized` ($\le 120$), `CHECK (0 < t_o <= t_m <= t_p)`, `progress_c` $\in [0,1]$, `status` (`TODO`, `IN_PROGRESS`, `IN_REVIEW`, `DONE`, `CANCELLED`). |
| **Planejamento** | `dependencies` | PK `(pred_id, succ_id)`; `CHECK (pred_id <> succ_id)`; aciclicidade validada por ordenação topológica antes do `COMMIT`. |
| **Planejamento** | `risks` | PK `id`, FK `task_id`; `prob_p` $\in [0,1]$, `impact_days >= 0`, `is_active`, `evidence_event_id` (FK opcional). |
| **Governança IA** | `draft_risks` | PK `id`, FKs `project_id`, `task_id`; `base_state_version`, `status` (`DRAFT`, `PROMOTED`, `EXPIRED`, `REJECTED`); cota máx. 3 ativos por `state_version`; peso zero no simulador. |
| **Simulação** | `simulation_jobs` | PK `id`, FK `project_id`; fila `FOR UPDATE SKIP LOCKED`, `base_state_version`, `seed`, `iterations` (`10000`), `status` (`QUEUED`, `RUNNING`, `COMPLETED`, `FAILED`). |
| **Simulação** | `simulation_scenarios` | PK `id`, FKs `job_id`, `project_id`; `scenario_label` (`BASELINE`, `WHAT_IF`), `base_state_version`, `is_stale`, métricas ($T_{\mathrm{CPM}}, \bar{F}, P_{50}, P_{85}, P_{95}$), `crit_indices` (`JSONB`), deltas CRN. |
| **Governança IA** | `ai_proposals` | PK `id`, FK `scenario_id`; `action_type`, `category` (`1` ou `2`), `base_state_version`, `proposed_diff` (`JSONB`), `raw_rationale_unverified`, `verifier_passed`, `status` (`PENDING_APPROVAL`, `APPROVED`, `REJECTED`, `STALE`, `EXPIRED`). |
| **Rastreabilidade** | `project_events` | PK `id`, FKs `project_id`, `task_id`; `delivery_id` (`UNIQUE`), `event_type`, `payload_meta` (`JSONB` sem PII), `observed_at`. |
| **Auditoria** | `audit_logs` | PK `id` (`BIGSERIAL`), FK `project_id`; `prev_hash`, `hash` (SHA-256), `UNIQUE (project_id, prev_hash)`; `UPDATE`/`DELETE` revogados + trigger `BEFORE INSERT` com `pg_advisory_xact_lock(project_id)`. |
| **Auditoria** | `audit_anchors` | PK `anchor_id`, FK `log_id`; `head_hash`, `anchored_at`, `auth_scheme` (`ED25519`), `signature`, `external_uri`. |

---

## 4. Estrutura Prevista em `Codigo/sistema/`

```text
Codigo/sistema/
├── docker-compose.yml          # core-net, ai-isolated-net, postgres:16, proxy TLS
├── migrations/                 # SQL das 11 tabelas, triggers e permissões
├── cmd/
│   ├── core-pm/                # Core PM Service (API REST, Webhooks, Fail-Closed, UI)
│   ├── sim-worker/             # Simulation Worker (SKIP LOCKED + motor poc-engine)
│   └── ai-agent/               # AI Agent Service (módulo Go isolado, sem driver SQL)
├── internal/
│   ├── domain/                 # Entidades, validação de DAG e regras de progresso
│   ├── audit/                  # Cadeia SHA-256, âncora Ed25519 e verificador CA2
│   ├── governance/             # Allowlist NFKC 5 estágios, classificador, verificador numérico
│   └── llm/                    # Adapter OpenAI/Ollama (Llama-3) + Gemini 2.5 Flash + Stub
└── web/                        # Interface mínima anti-viés sob CSP estrita
```
