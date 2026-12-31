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
    Core <-->|"Allowlist JSON Sanitizada\nX-Internal-Token (SHA-256)\n(Sem driver/rota SQL)"| AI["AI Agent Service (Go)\n(ai-isolated-net)"]
    AI <-->|"HTTP CONNECT :443\nAllowlist + Anti-DNS Rebinding"| Proxy["LLM Egress Proxy (Go)\n(ai-isolated-net + egress-net)"]
    Proxy <-->|"TLS"| LLM["LLM Runtime (Llama-3 / Gemini 2.5 Flash)\ntemperature = 0.0"]
    Core -->|"JSON/HTML CSP Estrita\nCartão Mínimo Cat. 2"| UI["Interface Web Mínima\nAprovação Humana"]
```

### Isolamento de Sub-redes
1. **`core-net` (interna):** Conecta exclusivamente `Core PM Service` (*dual-homed*), `PostgreSQL 16` e `Simulation Worker`. Nenhum serviço de IA possui interface ou rota para esta rede.
2. **`ai-isolated-net` (isolada):** Conecta apenas a interface secundária do `Core PM Service` ao `AI Agent Service` e ao `llm-egress-proxy`. O `core-pm` não armazena chaves de LLM nem importa `internal/llm`, comunicando-se exclusivamente via HTTP M2M (`X-Internal-Token` $\ge 32$ chars, comparado via `SHA-256` em tempo constante). O binário do `AI Agent Service` **não importa drivers SQL** (`libpq`/`pgx`), não recebe credenciais de banco e sai exclusivamente pelo proxy `cmd/llm-egress-proxy` (HTTP `CONNECT :443`, allowlist estrita e bloqueio de IPs privados/loopback/link-local em `net.Dialer.Control` contra *DNS rebinding*, sem `alpine/socat`).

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

## 3. Esquema Relacional (PostgreSQL 16 — 19 Tabelas de Domínio + 1 Tabela Técnica `schema_migrations` / Migrações `001..010`)

| Camada | Tabela | Chaves & Invariantes Críticos |
| :--- | :--- | :--- |
| **Planejamento** | `projects` | PK `id` (UUID); `target_days > 0`, `state_version >= 1` monotônico, `baseline_version`, `c_rev` $\in [0{,}5; 0{,}95]$ (`0.80`), `lambda > 0` (`4.0`), `icon_data_url` ($\le 2$ MiB, anti-SVG/XSS, `008`) e *soft delete* (`deleted_at`, `deleted_by`, `005`). |
| **Planejamento** | `tasks` | PK `id`, FK `project_id`; `external_key`, `title_sanitized` ($\le 120$), `CHECK (0 < t_o <= t_m <= t_p)`, `needs_estimate` (`007`), `progress_c` $\in [0,1]$, `status` (`TODO`, `IN_PROGRESS`, `IN_REVIEW`, `DONE`, `CANCELLED`). |
| **Planejamento** | `dependencies` | PK `(pred_id, succ_id)`; `CHECK (pred_id <> succ_id)`; aciclicidade validada por ordenação topológica antes do `COMMIT`. |
| **Planejamento** | `risks` | PK `id`, FK `task_id`; `prob_p` $\in [0,1]$, `impact_days >= 0`, `is_active`, `evidence_event_id` (FK opcional). |
| **Governança IA** | `draft_risks` | PK `id`, FKs `project_id`, `task_id`; `base_state_version`, `status` (`DRAFT`, `PROMOTED`, `EXPIRED`, `REJECTED`); cota máx. 3 ativos por `state_version`; peso zero no simulador. |
| **Simulação** | `simulation_jobs` | PK `id`, FK `project_id`; fila `FOR UPDATE SKIP LOCKED`, `base_state_version`, `seed`, `iterations` (`10000`), `status` (`QUEUED`, `RUNNING`, `COMPLETED`, `FAILED`). |
| **Simulação** | `simulation_scenarios` | PK `id`, FKs `job_id`, `project_id`; `scenario_label` (`BASELINE`, `WHAT_IF`), `base_state_version`, `is_stale`, `is_partial` (`007`), métricas ($T_{\mathrm{CPM}}, \bar{F}, P_{50}, P_{85}, P_{95}$), `crit_indices` (`JSONB`), deltas CRN. |
| **Governança IA** | `ai_proposals` | PK `id`, FK `scenario_id`; `action_type`, `category` (`1` ou `2`), `base_state_version`, `proposed_diff` (`JSONB`), `raw_rationale_unverified`, `verifier_passed`, `status` (`PENDING_APPROVAL`, `APPROVED`, `REJECTED`, `STALE`, `EXPIRED`). |
| **Rastreabilidade** | `project_events` | PK `id`, FKs `project_id`, `task_id`; `delivery_id` (`UNIQUE`), `event_type`, `payload_meta` (`JSONB` sem PII), `observed_at`. |
| **Auditoria** | `audit_logs` | PK `id` (`BIGSERIAL`), FK `project_id`; `prev_hash`, `hash` (SHA-256), `UNIQUE (project_id, prev_hash)`; `UPDATE`/`DELETE` revogados + trigger `BEFORE INSERT` com `pg_advisory_xact_lock(project_id)`. |
| **Auditoria** | `audit_anchors` | PK `anchor_id`, FK `log_id`; `head_hash`, `anchored_at`, `auth_scheme` (`ED25519`), `signature`, `external_uri`. |
| **Identidade (MVP)** | `users` | PK `id` (UUID); `email` (`UNIQUE`), `password_hash` (`bcrypt`), `full_name`, `role` global mínimo (`AUDITOR`), `avatar_data_url` ($\le 1$ MB), vínculos OAuth 2.0 `github_id`, `github_username`, `github_token_encrypted` (AES-256-GCM) e `google_sub` (`004`). |
| **Identidade (MVP)** | `project_members` | PK `(project_id, user_id)`; `role` por projeto (`MANAGER`, `DEVELOPER`, `AUDITOR`) derivado do GitHub ou atribuído pelo Gestor com trava *Last-Manager*, isolamento anti-IDOR e proteção imutável do titular do repositório (`is_repo_owner`). |
| **Integração (MVP)** | `project_github_integrations` | PK `project_id`; `repo_owner`, `repo_name` (índice parcial único em projetos ativos), `access_token_enc` e `webhook_secret_enc` (AES-256-GCM), `sync_status` e sincronização idempotente UUID v5 (`RFC 4122`). |
| **Notificações** | `project_notifications` | PK `id` (UUID), FKs `project_id`, `recipient_id` (`006`); convites governados (`invited_role`, `status`), leitura/resposta/exclusão restritas a `recipient_id` (anti-IDOR). |
| **Fluxo GitHub** | `github_pull_requests` | PK `id`, `UNIQUE (project_id, number)` (`007`); `title`, `state`, `author_login`, `reviewers` (`JSONB`), `merged_by_login`, `linked_issue_number`, FK opcional `task_id` (visível apenas a membros do projeto). |
| **Fluxo GitHub** | `github_commits` | PK `(project_id, sha)` (`007`); `message_sanitized` (sem *trailers* pessoais/e-mails), `author_login`, `branch`, `committed_at`, FK opcional `task_id`. |
| **Fluxo GitHub** | `ci_runs` | PK `id`, `UNIQUE (project_id, run_id, attempt)` (`007`); `workflow_name`, `conclusion`, `attempt`, `started_at`, `completed_at`, `html_url`. |
| **Fluxo GitHub** | `github_sync_cursors` | PK `(project_id, resource, branch)` (`007`); cotas primárias e cursores de paginação por recurso da API REST do GitHub. |

> **Tabela técnica de controle (fora das 19 de domínio):** `schema_migrations (version TEXT PRIMARY KEY, checksum_sha256 CHAR(64) NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`, gerenciada exclusivamente pelo runner `cmd/migrate` com `pg_advisory_xact_lock`, checksum SHA-256 *fail-closed* e `REVOKE ALL` para `PUBLIC`, `gdg_app` e `gdg_app_login`.

### Separação de Privilégios, Persistência 100% PG16 & Caches Voláteis (Issue `#4`)
- **Separação de papéis:** `cmd/migrate` executa com credencial owner/migração (`MIGRATION_DATABASE_URL`, ex.: `gdg_migrator`/`gdg_admin`), aplica `migrations/001..010` de forma idempotente (com detecção de *baseline* para volumes pré-existentes; `009` só entra no *baseline* se `gdg_app_login` existir **e** `fn_audit_logs_chain_insert` tiver `prosecdef = true`) e define/rotaciona a senha de `gdg_app_login` via `set_config(..., true)` + `DO $$ EXECUTE format(...) $$` na mesma transação (sem senha hardcoded em SQL nem log de segredos).
- **Runtime restrito (`gdg_app_login IN ROLE gdg_app`):** `core-pm` e `sim-worker` operam estritamente como `gdg_app_login` (`NOSUPERUSER`, `NOCREATEDB`, `NOCREATEROLE`, `NOREPLICATION`). A `009_gdg_app_login_and_grants.sql` concede DML às **17** tabelas de domínio mutáveis (as 2 tabelas de auditoria recebem apenas `SELECT, INSERT`) e `USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public`, mantém `UPDATE`/`DELETE`/`TRUNCATE` revogados em `audit_logs`/`audit_anchors` e converte `fn_audit_logs_chain_insert()` para `SECURITY DEFINER SET search_path = public, pg_temp` para que o `SELECT ... FOR UPDATE` da cadeia SHA-256 funcione sob `gdg_app`. O `ai-agent` permanece com **zero** driver SQL, credencial ou rota em `core-net`.
- **Zero *split-brain* (`s.pg != nil`):** todo estado durável (`projects`, `tasks` incluindo as 8 colunas `007`, `dependencies`, `risks`, `simulation_jobs`/`simulation_scenarios`, `ai_proposals`, `draft_risks` com status canônico `DRAFT|PROMOTED|EXPIRED|REJECTED`, `project_github_integrations`, `project_notifications`, `github_pull_requests`, `github_commits`, `ci_runs`, `project_events`, `audit_logs`) é lido e persistido diretamente no PostgreSQL 16 (zero merge ou fallback silencioso em RAM). O modo em memória (`s.store`) atua apenas quando `DATABASE_URL` está ausente (testes unitários / dev offline).
- **Caches voláteis permitidos em memória (não duráveis):** `s.boards` (TTL 45s GitHub Projects v2 + escopos 10m, Issue `#19`), `s.autoSync` (timers adaptativos, ETags e semáforo, Issue `#36`), `s.oauthNonces` (nonces OAuth efêmeros), `s.syncNameLast` (cooldown 3s, Issue `#20`) e `s.aiLimiter` (6 chamadas/min por projeto).
- **Transações de governança IA (`Issue #5`, sem nova tabela):** `internal/storage/governance_tx.go` serializa cota de `draft_risks` (`<= 3` por `state_version`), expiração/marcação `STALE` (`409` commitado), promoção `PROMOTED` → proposta Cat. 2 (`ACTIVATE_OR_MITIGATE_RISK` com `CompareCRN` fora da tx; `risks` só recebe linha na aprovação humana) e aplicação atômica das 4 mutações Cat. 2 via `SELECT ... FOR UPDATE` em `projects`. `internal/api/ai_crn.go` monta o `EvalContext` real e executa `CompareCRN` com `seed`/`iterations` do baseline; `web/src/lib/governance-api.ts` consome as rotas reais sem dual-schema (`DRAFT|PROMOTED|EXPIRED|REJECTED`).
- **Motor com cópula gaussiana e fila `SKIP LOCKED` (`Issue #6`, `010_simulation_metrics.sql`, mantém 19 tabelas):** `internal/simulation/copula.go` porta `RegularizedIncompleteBeta`, `InverseRegularizedIncompleteBeta` (híbrido Newton-Bisseção com `lbeta` pré-computado), `CholeskyLower` (`MaxCholeskyDim = 500`, permutado junto à ordenação por `t.ID`) e `P(F ≤ meta)`, compartilhados entre baseline e `CompareCRN` (`DefaultSeed = 420042`, `DefaultIterations = 10000`). `010_simulation_metrics.sql` adiciona colunas `DEFAULT` (`correlation_rho`, `attempt_count`, `error_message`, `heartbeat_at` em `simulation_jobs`; `prob_target`, `mcse_mean`, `correlation_rho`, `distribution` JSONB compacto `<= 100` bins em `simulation_scenarios`), `idx_simulation_jobs_active_dedup` e `UNIQUE (job_id, scenario_label)`. `cmd/sim-worker` consome via `FOR UPDATE SKIP LOCKED`, hidrata fora do lock, envia *heartbeat* a cada `60s`, executa *reclaim* com `MAX_ATTEMPTS = 3` (`COALESCE(heartbeat_at, started_at)`), conclui via `CompleteJobTx` e respeita `SIGTERM` (`context.WithoutCancel`, `25s`). `sqlLatestBaselineScenario` ordena por `base_state_version DESC, created_at DESC`.

---

## 4. Auto-Sync Adaptativo do GitHub e Leitura Interna Segura (`#35`, `#36`)

- **Máquina de estados sob demanda (`internal/api/github_autosync.go`):** projetos ociosos ficam em `IDLE` (`0 req/h`). Acessos reais de membros autenticados (excluindo polling `?background=1` e `GET /github/sync-status`) acordam o scheduler em goroutine assíncrona controlada por semáforo global (`MaxConcurrent = 4`, cancelável via `SIGTERM`). O intervalo inicia em `30 s`, escalona sem mudanças para `5 min` $\rightarrow$ `10 min` (teto), reinicia para `30 s` ao detectar mudanças e retorna a `IDLE` após `30 min` sem acesso real.
- **Requisições condicionais e resiliência:** envia `If-None-Match` (`ETag` por projeto/endpoint, limpo em troca de repositório) aproveitando `304 Not Modified` sem descontar da cota primária (com fallback SHA-256). Separa `403`/`429` de *rate limit* (`BACKOFF` até o reset) de falhas `401`/`403` de autenticação (`PAUSED_AUTH` após 3 falhas com `last_error` sanitizado). Sync manual (`POST /github/sync`) é restrito a `MANAGER`, retorna `202 Accepted` se `inFlight` e aplica cooldown de `10 s` (`429`).
- **Leitura interna formatada (`internal/githubsync/detail.go` + `SafeMarkdown`):** `GET /activity/detail` retorna Markdown sanitizado (truncamento de *patch* em 400 linhas, remoção de comentários HTML, *trailers* pessoais, e-mails e JWTs) renderizado em React puro sem `dangerouslySetInnerHTML`.
- **GitHub Projects v2 via GraphQL (`#19`, `internal/githubsync/projects_v2.go`):** 6 endpoints REST (`GET/POST /github/boards`, `GET /github/boards/available`, `POST /github/boards/link`, `POST /github/boards/{boardID}/items`, `PATCH /github/boards/{boardID}/items/{itemID}/status`) com RBAC `fail-closed`, anti-*confused deputy* de `boardID`, escopo OAuth `project` restrito a `mode=connect`, atualização do token de fallback do dono no `mode=connect`, cache estrutural em memória (`TTL 45s`, LRU cap `128`, `sync.Mutex`) + cache de escopos por `(userID, sha256(token))`, zero nova tabela PG16 (mantém as 19 tabelas) e auditoria `GITHUB_BOARD_*` em `audit_logs` sem PII/tokens.

---

## 5. Estrutura Implementada em `Codigo/sistema/`

```text
Codigo/sistema/
├── docker-compose.yml          # Full-stack: postgres, migrate, core-pm, sim-worker, ai-agent, llm-egress-proxy, web
├── docker-compose.production.yml # Overlay produção: migrate, core-pm, sim-worker, llm-egress-proxy, ai-agent, web e caddy proxy
├── Dockerfile.migrate          # Runner one-shot non-root com COPY migrations/ (Go 1.24 → Alpine 3.21)
├── Dockerfile.core-pm          # Build multi-stage non-root (Go 1.24 → Alpine 3.21)
├── Dockerfile.sim-worker       # Build multi-stage non-root (Go 1.24 → Alpine 3.21)
├── Dockerfile.ai-agent         # Build multi-stage non-root isolado (sem drivers SQL nem governance)
├── Dockerfile.llm-egress-proxy # Proxy HTTP CONNECT TLS allowlist non-root (stdlib Go, zero SQL/chaves)
├── migrations/                 # SQL das 19 tabelas de domínio (001–008) + roles/grants/SECURITY DEFINER (009)
├── cmd/
│   ├── migrate/                # Runner idempotente com pg_advisory_xact_lock e provisionamento gdg_app_login
│   ├── core-pm/                # Core PM Service (API REST, OAuth 2.0/JWT/RBAC, Webhooks, Fail-Closed, zero internal/llm)
│   ├── sim-worker/             # Simulation Worker (SKIP LOCKED + motor Monte Carlo)
│   ├── ai-agent/               # AI Agent Service (isolado em ai-isolated-net, X-Internal-Token, sem driver SQL)
│   └── llm-egress-proxy/       # Proxy HTTP CONNECT :443 com allowlist e proteção anti-DNS rebinding
├── internal/
│   ├── aicontract/             # Contratos DTO puros (catálogo de modelos) sem acoplamento a internal/llm
│   ├── api/                    # Handlers REST (auth, oauth, workspace, github, ai, governance, simulations)
│   ├── auth/                   # JWT HS256, OAuth state HMAC, RBAC, bcrypt e validação por magic bytes
│   ├── crypto/                 # Criptografia autenticada AES-256-GCM para tokens e segredos GitHub
│   ├── domain/                 # Entidades, validação de DAG acíclico e regras híbridas de progresso
│   ├── githubsync/             # Sincronizador GitHub (UUID v5 RFC 4122, anti-SSRF / anti-path-traversal)
│   ├── audit/                  # Cadeia SHA-256, âncora Ed25519 e verificador CA2
│   ├── governance/             # Allowlist NFKC 5 estágios, classificador fail-closed, verificador numérico
│   ├── llm/                    # Adapter multi-provedor: OpenAI/Ollama (Llama-3) + Gemini 2.5 Flash + Stub
│   ├── simulation/             # Motor CPM + PERT-Beta + Monte Carlo + CRN + histograma 12 faixas + RF12
│   ├── storage/                # Persistência PostgreSQL 16 via pgx/v5 (pgxpool)
│   └── webhook/                # Validador HMAC-SHA256 constant-time e parser de eventos GitHub/CI
├── experiments/                # Pipelines experimentais Python (dim2_synthetic_regimes.py, dim5_llm_benchmark.py)
└── web/                        # Interface Tática (React 19 / TanStack Start, zero mocks) + Dockerfile multi-stage
```

## 6. Contrato de Perfil & Backfill OAuth (Issue `#20`)
- **`auth.SanitizeDisplayName(raw, maxRunes)`:** remove controles ASCII (`< 0x20`, `0x7f`) e caracteres de formato/bidi Unicode (`unicode.Cf`), aplica `strings.TrimSpace` e mede comprimento em runes (`utf8.RuneCountInString`).
- **`fetchGitHubProfile` / `fetchGoogleUserInfo`:** retornam `RawName` (sanitizado, sem fallback) separado de `Name` (com fallback para `login`/`email`), permitindo que `shouldBackfillDisplayName(currentName, login, email)` preencha `users.name` apenas quando vazio ou igual a `login`, `"@login"` ou prefixo local do e-mail (antes de `syncGitHubAvatarIfEmpty` em `mode=connect`), sem jamais sobrescrever nomes personalizados.
- **`POST /api/v1/users/me/sync-github-name`:** lê exclusivamente `claims.Sub`, valida `GitHubConnected && GitHubTokenEnc != ""`, decripta via `AES-256-GCM`, consulta `/user` no cliente HTTP hardened (`s.oauthHTTPClient()`), trata `401` do GitHub como `401` amigável orientando reconexão e retorna `422` quando `RawName` estiver vazio no GitHub.
- **Zero migração SQL:** `users.name` já existe nas 19 tabelas do PostgreSQL 16 e `GET /api/v1/auth/me` consulta o registro fresco diretamente no repositório.

## 7. Pipeline de Webhooks, `ApplyGitEvent`, Debounce 30s & `CI_FAILURE` (Issue `#7`)
- **Zero nova tabela SQL (19 tabelas intactas):** `project_events.event_type` é `TEXT NOT NULL` sem `CHECK` (`001_initial_schema.sql:55`), aceitando `CI_SUCCESS`/`CI_FAILURE`/`ISSUE_UPDATED`/`PR_REVIEW_SUBMITTED`/`PUSH`/`MEMBER_UPDATED` sem erro `23514`. `task_id` converte `""` → SQL `NULL` (zero erro `22P02`).
- **Fluxo atômico (`ApplyWebhookEventTx`):** `SELECT id FROM projects WHERE id = $1 FOR UPDATE` (quando `bumpVersion || member_remove`) → `InsertProjectEventIfNew` (retorno cedo sem efeitos colaterais em duplicata) → `UPDATE tasks SET status, progress_c, updated_at` (preservando `t_o, t_m, t_p` e `needs_estimate`) → `BumpProjectStateVersion` (somente quando há mutação de `Task`) → verificação *Last-Manager* + preservação de `is_repo_owner` em `member:removed` → `InsertAuditLog`.
- **Ciclo de vida e risco residual:** `webhook.Debouncer` (`30s` padrão) e `ciAITrigger` (`10 min` TTL, semáforo máx. 2 não bloqueante) encerram via `StopWebhookDebouncer()` registrado **após** `defer cleanup()` em `cmd/core-pm/main.go` (LIFO), cancelando `rootCtx` antes de `wg.Wait()`. Em ambientes multi-réplica/scale-to-zero, timers em memória não sobrevivem a restart (mitigação parcial: `idx_simulation_jobs_active_dedup`).
- **Contrato de leitura:** `GET /api/v1/projects/{projectID}/events?event_type=&limit=` usa allowlist fechada e clamp dedicado (`1..50`, default `20`), com paridade PG16 e modo memória.
