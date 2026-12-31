# PRD — Gêmeo Digital Governado (TCC 2)

> **Fonte de Verdade:** Derivado integralmente de [Docs/monografia/Main.tex](monografia/Main.tex) (UnB/FCTE — Engenharia de Software).  
> **Escopo do Código Integrado:** `Codigo/sistema/` (preservando intactos `Codigo/poc-engine/` e `Docs/monografia/` conforme `CONSTRAINTS.md` C1, C2 e C8).

---

## 1. Visão do Produto e Problema de Negócio

O **Gêmeo Digital Governado** apoia gestores de software no acompanhamento tático de cronogramas (releases, marcos contratuais e épicos multi-equipe) conectando eventos reais de engenharia (GitHub/CI) a um motor estocástico (CPM + PERT-Beta + Monte Carlo + Cópula Gaussiana + CRN) e a uma camada de IA agêntica sob contenção determinística *fail-closed* e aprovação humana explícita.

- **Taxonomia de Kritzinger:** A sincronização automatizada GitHub/CI → modelo virtual corresponde a uma **Sombra Digital**. A aprovação humana altera exclusivamente a **linha de base virtual**, sem escrita automática no repositório de código. A operação manual de quadros **GitHub Projects v2** (`/projects/$projectId/boards`, Issue `#19`) é uma ação **estritamente humana** (zero escrita automática por IA ou simulador).
- **Alimentação de Estimativas:** As estimativas de três pontos $(t_o, t_m, t_p)$ são informadas por **opinião de especialista** (ou regra empírica causal em 2 níveis no *backtesting*). A IA apenas **sugere** ajustes (Categoria 2), efetivados somente após aprovação do gerente.

---

## 2. Requisitos Funcionais (`RF01`–`RF12`)

| ID | Requisito | Pacotes TCC2 |
| :--- | :--- | :--- |
| **RF01** | CRUD de projetos, membros e papéis (Gerente, Desenvolvedor, Auditor), metas (`target_days`), `c_rev` e `lambda`. | E02, E03, E11 |
| **RF02** | CRUD de WBS, tarefas (`t_o`, `t_m`, `t_p`, `progress_c`, `status`), dependências $FS$ (validação de DAG acíclico) e riscos discretos de Bernoulli (`prob_p`, `impact_days`). | E02, E03, E11 |
| **RF03** | Ingestão idempotente de *webhooks* GitHub/CI (`issues`, `pull_request`, `check_suite`/`workflow_run`) com validação HMAC-SHA256 e `delivery_id` único. | E02, E04 |
| **RF04** | Atualização automática de estado e progresso híbrido ($c_i$), incremento monotônico de `state_version`, *debounce* de 30 s e marcação `is_stale` em cenários obsoletos, com persistência 100% em PostgreSQL 16 (zero *split-brain* RAM vs. banco quando `DATABASE_URL` está ativo). | E04 |
| **RF05** | Cálculo determinístico do Caminho Crítico (CPM: $ES, EF, LS, LF, TF$) com ordenação topológica $\mathcal{O}(\lvert V\rvert+\lvert E\rvert)$. | PoC + E05 |
| **RF06** | Simulação de Monte Carlo concorrente ($N=10.000$, PERT-Beta + Bernoulli + Cópula Gaussiana) gerando $\bar{F}$, $P_{50}$, $P_{85}$, $P_{95}$, $P(F \le \text{meta})$, $\mathrm{IC}_i$ e MCSE, via fila `FOR UPDATE SKIP LOCKED`. | PoC + E05, E06 |
| **RF07** | Assistência por IA agêntica isolada consumindo apenas *allowlist* sanitizada para síntese de status, rascunhos de risco e propostas de replanejamento (*what-if*). | E07, E10 |
| **RF08** | Classificação estática *fail-closed* no servidor (Cat. 1 autônoma controlada, Cat. 2 retida em fila, demais valores `REJECTED` + `SECURITY_POLICY_VIOLATION`). | E07, E10 |
| **RF09** | Fila de aprovação humana para Cat. 2 com recálculo prévio via Números Aleatórios Comuns (CRN) exibindo $\Delta P_{50}$, $\Delta P_{85}$, $\Delta P_{95}$ e $\Delta\mathrm{IC}_i$, concorrência otimista (`STALE`) e trava simétrica de deriva ($\pm 30\%$ / $\pm 20\%$). | E07, E11 |
| **RF10** | Trilha de auditoria imutável (`audit_logs`) encadeada por SHA-256 por projeto e ancoragem externa WORM assinada exclusivamente com Ed25519. | E02, E04, E10 |
| **RF11** | Interface web mínima funcional com tabela crítica ($\mathrm{IC}_i$, $TF_i$), resumo quantílico, alertas `RF12` e cartão segregado de aprovação Cat. 2 (racional da IA recolhido por padrão, texto puro). | E11 |
| **RF12** | Motor de regras determinísticas de alerta no `Core PM Service` (disparo imediato quando $P_{85}$ viola a meta ou $\mathrm{IC}_i$ excede limiar, independente da IA). | E05, E11 |

---

## 3. Requisitos Não Funcionais (`RNF01`–`RNF09`)

| ID | Requisito | Critério Verificável |
| :--- | :--- | :--- |
| **RNF01** | Autenticação JWT e autorização RBAC | Rotas Cat. 2 retornam `403 Forbidden` para papéis não-Gerente. |
| **RNF02** | Minimização de dados e privacidade (*allowlist*) | Zero código-fonte, *diffs*, logs de CI ou PII enviados ao LLM; títulos ≤ 120 chars, resumos ≤ 280 chars. |
| **RNF03** | Integridade e não-repúdio da auditoria (CA2) | `UPDATE`/`DELETE` revogados + trigger bloqueante + cadeia SHA-256 + âncora Ed25519 (100% detecção em CA2). |
| **RNF04** | Segurança de saída e proteção XSS | JSON Schema `additionalProperties: false`, renderização em texto puro e `CSP: default-src 'self'; script-src 'self'; img-src 'self' data:; object-src 'none'`. |
| **RNF05** | Idempotência e resiliência de eventos | `delivery_id` único em `project_events` e *debounce* de 30 s. |
| **RNF06** | Desempenho computacional | (i) Motor em memória: mediana `< 500 ms` (200 tarefas, 300 deps, $N=10.000$); (ii) Ponta a ponta: $P_{95} < 2{,}0\text{ s}$. |
| **RNF07** | Controle de consumo e *rate limiting* de IA | Máximo 6 invocações/min por projeto, `max_tokens = 1024`, disparo condicional por relevância. |
| **RNF08** | Reprodutibilidade determinística | Resultados idênticos em `float64` entre 1, 4 e 16 *workers* via `Mix64`/`SplitMix64` e soma de Kahan. |
| **RNF09** | Rastreabilidade e fidelidade numérica | Amarração por `project_id`/`state_version`/`scenario_id` e verificador numérico pós-geração ($\pm 0{,}05$ / $\pm 0{,}01$). |

---

## 4. Provedores de LLM Suportados (`E07` / `E10` — `DEC-2`)
- **Experimento confirmatório (Dimensão 5 — `E10`):** Modelo único **Llama-3** (`temperature = 0.0`) via adapter compatível com API OpenAI/Ollama (`OLLAMA_BASE_URL`, `OLLAMA_API_KEY`, `LLAMA3_MODEL`).
- **Adaptador operacional no MVP (`Tática`, exclusivo dentro do `ai-agent`):** **Gemini 2.5 Flash** (`temperature = 0.0`, camada gratuita, chave enviada via header `x-goog-api-key`, auto-selecionado quando `LLM_PROVIDER` está vazio e `GEMINI_API_KEY` está configurada), catálogo operacional opcional (NVIDIA, Groq e OpenRouter exclusivamente com nomes canônicos `*_API_KEY`) e *stub* determinístico em testes automatizados (CI/TDD).
- **Isolamento estrito (Issue `#3`):** `core-pm` **não recebe** chaves nem importa `internal/llm`; toda inferência trafega por `core-pm` → `ai-agent` (M2M `X-Internal-Token` SHA-256 em tempo constante) → `llm-egress-proxy` (allowlist TLS HTTP `CONNECT`, `max_tokens = 1024`).

---

## 5. Rotas e Fluxos Reais do MVP (`Codigo/sistema/` — *Tática*)
- **Autenticação Federada OAuth 2.0 (UI) & Perfil (PostgreSQL 16):**
  - Na interface web *Tática*, o login de usuários finais ocorre exclusivamente via **OAuth 2.0 (GitHub e Google)**, sincronizando automaticamente o avatar público do GitHub. A rota `POST /api/v1/auth/register` (`bcrypt`, papel mínimo `AUDITOR`, bloqueio `400` anti-*mass assignment* de `role`) permanece disponível apenas na API para cobertura de suítes automatizadas.
  - `POST /api/v1/auth/login` & `GET /api/v1/auth/me` — Autenticação JWT HS256 (`RFC 7519`) com verificação anti-timing e restauração completa da sessão (`avatar_data_url`, `github_username`, `github_connected`).
  - `GET /api/v1/auth/oauth/{github,google}/start` & `POST /api/v1/auth/oauth/{github,google}/exchange` — Fluxo OAuth 2.0 (`RFC 6749`) para login e vinculação (`mode=login|connect`) protegido por `state` HMAC-SHA256, `nonce` único, `email_verified` e cofre AES-256-GCM (`NIST SP 800-38D`).
  - `PATCH /api/v1/users/me` — Atualização de nome (sanitizado contra controles ASCII/bidi Unicode `Cf`, `1..120` runes; `avatar_data_url` enviado apenas quando alterado/removido), vínculo GitHub e avatar validado por *magic bytes* (PNG/JPEG/WebP ≤ 1 MB) em `/profile`.
  - `POST /api/v1/users/me/sync-github-name` — Sincronização manual opcional (**"Usar nome do GitHub"** em `/profile`) usando exclusivamente o token do usuário autenticado (`claims.Sub`), preservando o nome atual se o perfil público do GitHub não possuir `name` (`422`). No login ou `mode=connect` (GitHub/Google), contas novas ou com nome vazio/`login`/`@login`/prefixo de e-mail recebem preenchimento automático com o nome real sanitizado, sem sobrescrever nomes personalizados.
  - **Responsividade mobile (`360px`–`430px`):** todas as rotas e modais garantem zero overflow horizontal (`scrollWidth <= innerWidth`), alvos de toque confortáveis (`>= 44px` no mobile), prevenção de auto-zoom no Safari iOS (`text-base sm:text-sm` em campos editáveis) e conformidade estrita com CSP (zero `style` inline em `milestones.tsx`).
- **Descoberta GitHub, Notificações, Proteção do Dono & Workspace Anti-IDOR:**
  - `GET /api/v1/github/repositories` & `POST /api/v1/github/repositories/import` — Lista repositórios acessíveis e importa projetos derivando o papel *server-side* (`admin`/`maintain` $\rightarrow$ `MANAGER`, `push`/`write` $\rightarrow$ `DEVELOPER`, `pull`/`triage` $\rightarrow$ `AUDITOR`) e emitindo convites automáticos em `project_notifications` (`006_notifications.sql`).
  - `GET /api/v1/notifications`, `POST /api/v1/notifications/{id}/respond`, `DELETE /api/v1/notifications/{id}` & `POST /api/v1/projects/{id}/invites` — Convites por `@github_username` ou e-mail com isolamento anti-IDOR (`recipient_id`). Convites para `AUDITOR` permitem acompanhamento acadêmico de repositórios privados sem exigir vínculo no GitHub; `DEVELOPER`/`MANAGER` permanecem *fail-closed* (`403`).
  - `DELETE /api/v1/projects/{id}` (*soft delete* `005`, restrito a `MANAGER`, com índice parcial único permitindo reimportação), `PATCH /api/v1/projects/{id}/icon` (ícone persistido em PG16 `008`, anti-SVG/XSS ≤ 2 MiB), `POST /api/v1/projects/{id}/leave` (saída voluntária no *Tática* para não-donos) e `DELETE /api/v1/projects/{id}/members/{userID}` (trava *Last-Manager* + proteção imutável do dono do repositório `is_repo_owner`).
  - Cinco visões do Fluxo GitHub (`/activity`, `/estimates`, `/unlinked`, `/bottlenecks`, `/milestones`), semântica de calibração pendente (`needs_estimate` / `is_partial`), vinculação transacional anti-IDOR (`/unlinked/link`) e modal de **Leitura Interna Segura** (`GET /activity/detail` + `SafeMarkdown` em React puro sem `dangerouslySetInnerHTML`).
- **Auto-Sync Adaptativo GitHub (`ETag`), Sync Manual `MANAGER` & Webhooks Idempotentes:**
  - `GET /api/v1/projects/{id}/github/sync-status` — Status em tempo real (`IDLE`, `ACTIVE`, `BACKOFF`, `PAUSED_AUTH`, `next_sync_at` RFC3339 e `last_error` sanitizado) sem tocar `lastAccessAt`; consumido pelo `SyncStatusPill` regressivo em português com pausa via *Page Visibility API* (`?background=1`).
  - Escalonador adaptativo (`IDLE` 0 req/h $\rightarrow$ acesso real acorda goroutine em `30 s` $\rightarrow$ `5 min` $\rightarrow$ `10 min` sem mudança $\rightarrow$ `IDLE` após `30 min` sem acesso), semáforo global (`MaxConcurrent = 4`) e requisições condicionais `If-None-Match` (`ETag` / `304 Not Modified`).
  - `POST /api/v1/projects/{id}/github/sync` — Restrito a `MANAGER` (`403`), retorna `202 Accepted` se `inFlight` e aplica cooldown de `10 s` (`429` com `retry_after_seconds`), sincronizando *issues* (UUID v5 `RFC 4122`), PRs, *commits* multi-branch sanitizados e `ci_runs`.
  - `POST /api/v1/webhooks/github/{projectID}` — Receptor de *webhooks* HMAC-SHA256 em tempo constante e idempotência por `delivery_id`.
- **Assistente IA Governado:**
  - `GET /api/v1/projects/{id}/ai/models` & `POST /api/v1/projects/{id}/ai/analyze` — Catálogo de provedores com indicação transparente de modo *live* vs. *stub* e diagnóstico de falhas; executa síntese (`summary`), rascunho em quarentena (`draft_risk`) ou proposta *what-if* Cat. 2 (`what_if`) sob sanitização NFKC em 5 estágios, *rate limit* (6/min), `EvalContext` real do PostgreSQL 16 (verificador numérico PT-BR com percentuais e fail-closed), simulação pareada CRN ($\Delta\bar{F}, \Delta P_{50}, \Delta P_{85}, \Delta P_{95}, \Delta\mathrm{IC}_i$), cota atômica (`<= 3` `DRAFT` por `state_version`), trava `STALE` (`409` commitado), expiração (`7d` / `Δv > 5`) e promoção `PROMOTED` → fila Cat. 2 (`422` sem `BASELINE`).
- **Simulação Assíncrona (`sim-worker`), Cópula Gaussiana & Histórico Real (`RF05`, `RF06`, `RNF06`, `RNF08`, Issue `#6`):**
  - `POST /api/v1/projects/{id}/simulations` — Restrito a `MANAGER`/`DEVELOPER` (`403` para `AUDITOR`); valida `iterations ∈ [100, 100000]` (padrão `10000`), `seed` (padrão `420042`) e `correlation_rho ∈ [0, 0.99]`; enfileira em `simulation_jobs` (`202 Accepted` com dedup atômico por `project_id, base_state_version`), mantendo prévia `allow_partial=true` síncrona limitada a `min(iterations, 2000)`.
  - `GET /api/v1/projects/{id}/simulations/jobs/{jobID}` — Polling autenticado com validação UUID (`400`) e isolamento anti-IDOR (`404` cross-project), retornando `t_cpm`, `mean_f`, `mcse_mean`, `p50`, `p85`, `p95`, `prob_target` (`P(F ≤ meta)`), `distribution` compacta e `alerts` (`[]` quando `is_stale = TRUE`).
  - Dashboard exibe KPI `P(F ≤ meta)`, parâmetros reais (`iterations`, `seed`, `ρ`), hidratação pós-F5 e histórico real (`GET /simulations/history`) em layout responsivo (`360px`–`430px` / desktop).

- **Webhooks Idempotentes, `ApplyGitEvent`, Debounce 30s & Alertas `CI_FAILURE` (Issue `#7`):**
  - `POST /api/v1/webhooks/github/{projectID}` opera *fail-closed* (`401` sem `webhook_secret` ou HMAC-SHA256 inválido, `400` sem `X-GitHub-Delivery`/`X-GitHub-Event` ou `repository.full_name` divergente, `413` acima de `1 MiB` via `http.MaxBytesReader`), ignora eventos não suportados (`ping`/`star`) e processa `InsertProjectEventIfNew` + transição `domain.ApplyGitEvent` + `bumpVersion` condicional + `audit_logs` em transação única `WithTx`.
  - Em `workflow_run`/`check_suite`, apenas `action == "completed"` gera classificação (`failure`/`timed_out`/`action_required`/`startup_failure` → `CI_FAILURE`; `success` → `CI_SUCCESS`; `requested`/`in_progress`/`cancelled`/`skipped`/`neutral` ignorados). `task_id` é resolvido via `github_pull_requests (project_id, number)` ou mantido `NULL`.
  - Debounce de `30s` (`webhook.Debouncer`) dispara `EnqueueSimulationJob` apenas quando `bumpVersion == true` (zero re-simulação em `CI_FAILURE`). Gatilho `CI_FAILURE` → `ai-agent` roda desacoplado com semáforo máx. 2 não bloqueante, dedup `(projectID, taskID)` com TTL de `10 min`, cota `MaxDraftRisksPerVersion` checada antes de `aiLimiter` e `task_id` pinned.
  - `GET /api/v1/projects/{id}/events?event_type=&limit=` valida `event_type` por allowlist fechada (`400` se inválido) e aplica clamp `1..50` (padrão `20`). Alertas `CI_FAILURE` aparecem no Dashboard (`<CiFailureAlerts />`), mesmo antes da primeira simulação, recolhidos (zero altura) quando vazios.
