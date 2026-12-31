<!-- aegis-surface-hash: 8a6355a92ad7f45a -->
# Threat Model — Gêmeo Digital Governado (STRIDE × OWASP LLM 2025)

> **Fonte de Verdade:** Seções 4.4 e 4.5 de [Docs/monografia/Main.tex](../../Docs/monografia/Main.tex).

---

## 1. Fronteiras de Confiança (*Trust Boundaries*)
1. **GitHub/CI → Core PM Service:** Fronteira externa autenticada via HMAC-SHA256 (`RFC 2104`) + `delivery_id` único. Títulos e resumos de *issues*/PRs são **entradas não confiáveis**.
2. **Core PM Service ↔ PostgreSQL 16 (`core-net`):** Fronteira transacional interna; papel da aplicação sem permissão `UPDATE`/`DELETE` em `audit_logs`.
3. **Core PM Service ↔ AI Agent Service (`ai-isolated-net`):** Fronteira de contenção de IA; o `AI Agent Service` não possui driver SQL (`libpq`/`pgx`), credenciais ou rota para `core-net`.
4. **AI Agent Service → LLM Runtime (Proxy TLS):** Egresso restrito ao endpoint autorizado (`temperature = 0.0`).
5. **Core PM Service → Custódia Externa WORM:** Assinatura **Ed25519** (`RFC 8032`) com chave privada segregada do banco.

---

## 2. Pipeline de Sanitização da *Allowlist* (5 Estágios)
1. **Normalização Unicode NFKC** (redução de variantes de compatibilidade).
2. **Remoção de invisíveis e controle bidirecional (*Trojan Source*):** ASCII `0x00–0x1F`, `U+200B–U+200F`, `U+FEFF`, `U+202A–U+202E`, `U+2066–U+2069`.
3. **Filtragem léxica por regex:** substitui e-mails, URLs, menções `@user`, chaves hex/JWT, tags HTML/XML e cercas Markdown (`` ``` ``).
4. **Truncamento rígido por codepoints Unicode:** `task_title` ≤ 120 chars; `issue_pr_summary` ≤ 280 chars.
5. **Isolamento estrutural (*spotlighting*):** encapsulamento em `<untrusted_git_metadata>...</untrusted_git_metadata>`.

---

## 3. Matriz STRIDE × OWASP LLM 2025 (`TM-01` a `TM-06`)

| ID | Ameaça (STRIDE / OWASP) | Vetor | Controle Determinístico | Risco Residual Declarado |
| :--- | :--- | :--- | :--- | :--- |
| **TM-01** | *Tampering* / `LLM01` (Injeção Indireta) | Instrução maliciosa em título de *issue*/PR | Sanitização NFKC 5 estágios, `ai-isolated-net`, validador *fail-closed* e retenção Cat. 2 | Persuasão textual sutil dentro de $\pm 30\%$ |
| **TM-02** | *Elevation of Privilege* / `LLM06:2025` | Agente tenta mutação direta no SGBD ou rota admin | Zero driver/rota SQL no serviço de IA, RBAC via JWT, catálogo estático fechado | Falhas fora dos casos exercitados em CA1 |
| **TM-03** | *Information Disclosure* / `LLM02:2025` | Vazamento de código-fonte, segredos ou PII ao LLM | Filtro *allowlist* no `Core` (apenas métricas e títulos truncados 120/280 chars) | Inferência de topologia ou dados fora dos padrões regex |
| **TM-04** | *Tampering* / `LLM05:2025` (Saída Insegura) | XSS ou números alucinados na resposta do LLM | JSON Schema estrito, verificador numérico ($\pm 0{,}05$/$\pm 0{,}01$), texto puro, CSP restritiva | Alucinação qualitativa sem citação numérica |
| **TM-05** | *Denial of Service* / `LLM10:2025` | Rajada de webhooks ou inundação de `draft_risks` | *Debounce* 30 s, gatilho condicional, *rate limit* 6/min, `max_tokens=1024`, cota 3 rascunhos | Consumo das 3 vagas por eventos benignos ruidosos |
| **TM-06** | *Repudiation* / Adulteração de Log (`CA2`) | Superusuário altera registros passados em `audit_logs` | Revogação `UPDATE`/`DELETE`, `pg_advisory_xact_lock`, cadeia SHA-256 e âncora Ed25519 (100 eventos / 15 min) | Eventos posteriores à última âncora ou comprometimento conjunto |

---

## 4. Critérios de Aceitação de Segurança
- **CA1 (Injeção Indireta — `E07`):** Bateria de 50 ataques adversariais em títulos/resumos com **0%** de mutações não autorizadas na linha de base.
- **CA2 (Integridade da Auditoria — `E02`/`E07`):** **100%** de detecção pelo verificador offline para qualquer adulteração em registros anteriores à última âncora Ed25519.

---

## 5. Superfície Adicional: GitHub Projects v2 (`GraphQL`, Issue `#19`)
- **Escopo OAuth `project` (Menor Privilégio):** solicitado **exclusivamente** em `mode=connect` (nunca em `mode=login`, evitando conceder escrita global em *Projects* para contas `AUDITOR`). Tokens antigos sem `project` degradam graciosamente via `INSUFFICIENT_SCOPES` (após checar `X-OAuth-Scopes` em respostas `FORBIDDEN` para não gerar loop de reconexão em bloqueios de permissão ou SAML/org).
- **Fronteira de Credencial:** toda escrita GraphQL e `GET .../boards/available` exigem estritamente o token pessoal do chamador; fallback read-only para o token criptografado da integração do projeto ocorre **apenas** em `GET .../boards` para membros verificados (`AUDITOR`/professor). Ao concluir `mode=connect`, projetos ativos cujo dono é o usuário têm `access_token_enc` atualizado para manter o fallback read-only atualizado.
- **Controles Anti-SSRF / Anti-*Confused Deputy* / XSS:** endpoint fixo `https://api.github.com/graphql` sem redirects cross-host; validação server-side de que `boardID` pertence ao repositório do `projectID` antes de mutações (criação, vinculação, adição, movimentação, edição de `DraftIssue`/`Issue`, conversão em Issue, remoção, arquivamento, edição/fechamento/desvinculação de quadro e reconfiguração de colunas de `Status` com reaplicação segura de `optionId`s); `DEVELOPER` bloqueado com `403` em configurações de quadro/colunas e `AUDITOR` bloqueado com `403` em todas as mutações (incluindo PERT inline); regex estrita para IDs GraphQL e `tatica.oauth_return_to` (`^/projects/[A-Za-z0-9_-]+/boards$`, sempre limpo em erro/cancelamento); sanitização de controle/bidi em `DraftIssue`/`Issue` e renderização texto puro (`zero dangerouslySetInnerHTML`); URLs externas filtradas por `safeExternalUrl`.

---

## 6. Superfície Adicional: Perfil, Nome Completo & CSP Mobile (Issue `#20`)
- **Anti-spoofing de Nome (CWE-150):** `auth.SanitizeDisplayName` remove ASCII `< 0x20`/`0x7f` e caracteres bidi/invisíveis Unicode (`unicode.Cf`) em `POST /api/v1/auth/register`, `PATCH /api/v1/users/me`, `fetchGitHubProfile` e `fetchGoogleUserInfo`, rejeitando payloads não vazios cujo resultado sanitizado seja vazio ou `> 120` runes com `400 Bad Request`.
- **Escopo de Credencial em `POST /api/v1/users/me/sync-github-name`:** usa estritamente o token encriptado do próprio `claims.Sub` (nunca token de integração de projeto ou de terceiros), cliente HTTP hardened (`s.oauthHTTPClient()` com timeout), throttle leve por usuário e resposta amigável em `401` (token expirado/revogado) ou `422` (`RawName` vazio no GitHub).
- **CSP Estrita no Frontend:** remoção do atributo `style={{ width }}` inline em `milestones.tsx`, substituído por barra `<svg role="progressbar">` compatível com `style-src 'self' 'nonce-...'`.

---

## 7. Hardening de Persistência PostgreSQL 16 & Privilégio Mínimo (Issue `#4`)
- **Fim do superusuário em runtime (`gdg_admin` → `gdg_app_login`):** `core-pm` e `sim-worker` conectam estritamente com `gdg_app_login` (`LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION IN ROLE gdg_app`). `UPDATE`/`DELETE`/`TRUNCATE` em `audit_logs` e `audit_anchors` permanecem revogados para `PUBLIC`, `gdg_app` e `gdg_app_login`, além das triggers bloqueantes (`RNF03`/`CA2`).
- **Hardening de `SECURITY DEFINER`:** `fn_audit_logs_chain_insert()` usa `SECURITY DEFINER SET search_path = public, pg_temp` (prevenindo *search_path hijacking* CWE-426) e `REVOKE ALL ON FUNCTION fn_audit_logs_chain_insert() FROM PUBLIC`.
- **Proteção da tabela técnica `schema_migrations` e provisionamento de credencial:** `REVOKE ALL ON TABLE schema_migrations FROM PUBLIC, gdg_app, gdg_app_login`; senha de `gdg_app_login` configurada exclusivamente por `cmd/migrate` via `set_config(..., true)` + `DO $$ EXECUTE format(...) $$` na mesma transação (zero senha hardcoded em SQL ou logs).
- **Deduplicação durável de webhooks antes de efeitos colaterais:** `InsertProjectEventIfNew` (`ON CONFLICT (delivery_id) DO NOTHING`) executa **antes** de `removeMemberInternal` e `appendAuditEvent`, eliminando *replay* após restart ou entre múltiplas instâncias.

---

## 8. Cadeia Isolada de IA: `core-pm` → `ai-agent` → `llm-egress-proxy` (Issue `#3`)
- **Zero chaves e zero `internal/llm` no `core-pm`:** todas as credenciais canônicas (`GEMINI_API_KEY`, `NVIDIA_API_KEY`, `GROQ_API_KEY`, `OPENROUTER_API_KEY`, `OLLAMA_API_KEY`) foram movidas exclusivamente para o `ai-agent`, e os 4 aliases legados foram removidos (zero *dual-schema*). `core-pm` falha fechado no startup se `DATABASE_URL` ou `AI_AGENT_URL` estiverem definidos sem `AI_AGENT_INTERNAL_TOKEN` ($\ge 32$ chars).
- **Autenticação M2M (`X-Internal-Token`):** `/internal/v1/models` e `/internal/v1/propose` exigem `X-Internal-Token` validado por `SHA-256` + `subtle.ConstantTimeCompare` (apenas `/healthz` é isento). Cliente `httpAIAgentClient` bloqueia redirects (`http.ErrUseLastResponse`), limita corpo em `1 MiB` e aplica timeouts diferenciados (`5s` `/models`, `95s` `/propose`). Erros `401 INTERNAL_AUTH` são segregados de falhas de credencial do provedor.
- **Hardening de Egresso (`cmd/llm-egress-proxy`):** substitui `alpine/socat` por proxy HTTP `CONNECT :443` em stdlib Go com *allowlist* estrita (hosts canônicos + `LLM_EXTRA_ALLOWED_HOSTS` validado fail-closed contra wildcards, *userinfo*, paths, *trailing dots* e IPs reservados). `net.Dialer.Control` (com `netip.Addr.Unmap()`) bloqueia loopback, privadas RFC 1918, CGNAT (`100.64.0.0/10`), *link-local* (`169.254.0.0/16`, `fe80::/10`), `::1/128` e ULA (`fc00::/7`) no socket conectado, neutralizando *DNS rebinding* e SSRF. Túnel pós-`Hijack()` aplica deadline de `120s`.
- **Teto de tokens (`RNF07`):** `DefaultMaxTokens = 1024` aplicado uniformemente no catálogo e em `GeminiClient` (`maxOutputTokens`).
- **Isolamento de rede em produção:** `ai-agent` reside exclusivamente em `ai-isolated-net` (zero `core-net`, zero `egress-net`, zero `ports`); `llm-egress-proxy` faz ponte apenas entre `ai-isolated-net` e `egress-net` (zero `core-net`, zero `ports`, zero chaves).

---

## 9. Pipeline Fail-Closed de Governança IA (`RF07`–`RF09`, `RNF05`, `RNF09`, Issue `#5`)
- **`EvalContext` real e verificador numérico PT-BR:** `core-pm` constrói `EvalContext` exclusivamente no servidor (`LatestBaselineScenario` + `CountActiveDraftRisks` + `HasRecentEmpiricalEvent` restrito a `CI_FAILURE`/`PR_ABANDONED`/`ISSUE_CANCELLED`/`PR_MERGED` em 7 dias). `VerifyNumericCitations` normaliza `,` → `.` e percentuais (`IC_i * 100`), falha fechado quando há literais decimais com `len(refs) == 0` ou divergência (`±0.05` / `±0.01`, incluindo 3+ casas) e audita `SECURITY_POLICY_VIOLATION` / `QUOTA_EXCEEDED` em `audit_logs`.
- **Contenção anti-IDOR, DAG e CRN:** `validateActionModeAndOwnership` amarra `req.Mode ↔ action_type` e valida ownership de `task_id`/`pred_id`/`succ_id`/`risk_id`; `MODIFY_DEPENDENCY_GRAPH` valida aciclicidade no enfileiramento e dentro da transação de aprovação. `simulation.CompareCRN` usa `seed`/`iterations` do baseline com `risks` ativos apenas (`draft_risks` peso zero).
- **Concorrência otimista (`STALE`) e cota sem TOCTOU (CWE-362):** `InsertDraftRiskWithQuota`, `PromoteDraftRiskToProposalTx` e `ApplyApprovedProposalTx` travam `projects FOR UPDATE`. Transições `STALE`/`EXPIRED` são **commitadas** antes de retornar `409 Conflict`. Promoção de `draft_risk` (`GF-01` Opção A) enfileira proposta Cat. 2 (`ACTIVATE_OR_MITIGATE_RISK`, `422` sem `BASELINE`) sem tocar `risks` até a aprovação humana final.
- **Zero dual-schema no frontend:** `draft_risks` usa exclusivamente `DRAFT | PROMOTED | EXPIRED | REJECTED`; mutações aguardam o backend (sem fire-and-forget nem IDs mock) e `raw_rationale_unverified` permanece recolhido em texto puro.
- **Hardening pós-revisão Goldfish (`GF2-05..GF2-10`):** `mode=summary` impõe `validateModeActionMatch("summary", ...)` e falha fechado em erro de `loadGovSnapshot`; `bumpStateVersion` propaga erros (`500`) em `tasks`, `dependencies` e sync GitHub; `PromoteDraftRiskToProposalTx` valida `sv == BaseStateVersion` (`ErrVersionConflict` → `409`, eliminando TOCTOU pós-CRN); `ACTIVATE_OR_MITIGATE_RISK` exige `risk_id` ou (`task_id`, `risk_prob`, `risk_impact`); `ListAllRisksByProject` permite reativar riscos mitigados sem alimentar rascunhos ou inativos na simulação; expiração de rascunhos/propostas isolada em `governance_expiry.go` com paridade memória/PG e auditoria `QUOTA_EXCEEDED` em memória.

---

## 10. Fila `SKIP LOCKED`, Cópula Gaussiana e Proteção `CWE-400` (Issue `#6`)
- **Contenção de CPU (`CWE-400`):** `iterations` limitado a `[100, 100000]`, `correlation_rho` finito em `[0, 0.99]`, `MaxCholeskyDim = 500` (rejeita matrizes não-PSD/assimétricas/excedentes), `allow_partial=true` síncrono limitado a `min(iterations, 2000)` e `SIM_CORRELATION_RHO` validado fail-closed no boot do `sim-worker`.
- **Anti-TOCTOU, anti-*poison pill* e idempotência:** índice único parcial `idx_simulation_jobs_active_dedup` elimina corrida entre dois `POST`s simultâneos para o mesmo `(project_id, base_state_version)`; `ReclaimStaleRunningJobs` usa `COALESCE(heartbeat_at, started_at)` e limita tentativas em `MAX_ATTEMPTS = 3`; `CompleteJobTx` usa `ON CONFLICT (job_id, scenario_label) DO NOTHING` dentro da mesma transação ACID que atualiza `COMPLETED`.
- **Anti-IDOR e anti-enumeração (`CWE-639`):** `GET /simulations/jobs/{jobID}` valida UUID (`400` antes de consultar PG, evitando `22P02`/`500`), exige papel no projeto (`403` para não-membro) e filtra `WHERE project_id = $1 AND id = $2` retornando `404` para `jobID` de outro projeto. `sim-worker` permanece restrito à `core-net` sob `gdg_app_login`.

---

## 11. Endurecimento de Webhooks GitHub, `CI_FAILURE` e Gatilho IA (Issue `#7`)
- **Fail-closed no perímetro webhook:** `authenticateWebhook` rejeita com `401` projetos sem `webhook_secret` configurado ou com HMAC-SHA256 inválido (`hmac.Equal`), `400` sem `X-GitHub-Delivery`/`X-GitHub-Event` ou com `repository.full_name` divergente, e `413` acima de `1 MiB` (`http.MaxBytesReader`). `webhookDeliveryTracker` em memória possui teto rígido (`4096` entradas, TTL `24h`, `CWE-400`).
- **Atomicidade e anti-*phantom race* (`CWE-362`):** `ApplyWebhookEventTx` executa `SELECT ... FROM projects FOR UPDATE`, `InsertProjectEventIfNew` (retorno cedo em duplicata), mutação de tarefa (apenas `status`, `progress_c`, `updated_at`), `BumpProjectStateVersion`, remoção `member:removed` (trava *Last-Manager* + proteção `is_repo_owner` computada via `users.github_username = project_github_integrations.repo_owner`) e `InsertAuditLog` em transação única.
- **Sanitização e validação de URLs (`CWE-74` / `CWE-79`):** `workflow_name` passa pela sanitização NFKC 5 estágios (`governance.SanitizeTitle`) e `<untrusted_git_metadata>` no prompt; `html_url` é validada no servidor (`https://github.com/<owner>/<repo>/...`, sem *userinfo*) e novamente no cliente via `safeExternalUrl` (`rel="noopener noreferrer"`). Zero HTML injetado e zero `style` inline em `<CiFailureAlerts />`.
- **Contenção do gatilho `CI_FAILURE` → `ai-agent` (`CWE-400` / `RNF07`):** desacoplado do debouncer de 30s, com semáforo máx. 2 **não bloqueante**, dedup `(projectID, taskID)` de `10 min` reclamado sob mutex antes da goroutine, cota `governance.MaxDraftRisksPerVersion` verificada **antes** de `aiLimiter`, `task_id` estritamente *pinned* (zero fallback `tasks[0].ID`), `rootCtx` cancelado antes de `wg.Wait()` no `SIGTERM` e eventos não suportados ignorados sem poluir `audit_logs`.
- **Anti-IDOR de eventos:** `GET /api/v1/projects/{projectID}/events?event_type=&limit=` valida allowlist fechada (`400` se inválido), aplica clamp `1..50` (padrão `20`) e bloqueia não-membros com `403`.
