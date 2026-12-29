# PRD — Gêmeo Digital Governado (TCC 2)

> **Fonte de Verdade:** Derivado integralmente de [Docs/monografia/Main.tex](monografia/Main.tex) (UnB/FCTE — Engenharia de Software).  
> **Escopo do Código Integrado:** `Codigo/sistema/` (preservando intactos `Codigo/poc-engine/` e `Docs/monografia/` conforme `CONSTRAINTS.md` C1, C2 e C8).

---

## 1. Visão do Produto e Problema de Negócio

O **Gêmeo Digital Governado** apoia gestores de software no acompanhamento tático de cronogramas (releases, marcos contratuais e épicos multi-equipe) conectando eventos reais de engenharia (GitHub/CI) a um motor estocástico (CPM + PERT-Beta + Monte Carlo + Cópula Gaussiana + CRN) e a uma camada de IA agêntica sob contenção determinística *fail-closed* e aprovação humana explícita.

- **Taxonomia de Kritzinger:** A sincronização automatizada GitHub/CI → modelo virtual corresponde a uma **Sombra Digital**. A aprovação humana altera exclusivamente a **linha de base virtual**, sem escrita automática no repositório de código.
- **Alimentação de Estimativas:** As estimativas de três pontos $(t_o, t_m, t_p)$ são informadas por **opinião de especialista** (ou regra empírica causal em 2 níveis no *backtesting*). A IA apenas **sugere** ajustes (Categoria 2), efetivados somente após aprovação do gerente.

---

## 2. Requisitos Funcionais (`RF01`–`RF12`)

| ID | Requisito | Pacotes TCC2 |
| :--- | :--- | :--- |
| **RF01** | CRUD de projetos, membros e papéis (Gerente, Desenvolvedor, Auditor), metas (`target_days`), `c_rev` e `lambda`. | E02, E03, E11 |
| **RF02** | CRUD de WBS, tarefas (`t_o`, `t_m`, `t_p`, `progress_c`, `status`), dependências $FS$ (validação de DAG acíclico) e riscos discretos de Bernoulli (`prob_p`, `impact_days`). | E02, E03, E11 |
| **RF03** | Ingestão idempotente de *webhooks* GitHub/CI (`issues`, `pull_request`, `check_suite`/`workflow_run`) com validação HMAC-SHA256 e `delivery_id` único. | E02, E04 |
| **RF04** | Atualização automática de estado e progresso híbrido ($c_i$), incremento monotônico de `state_version`, *debounce* de 30 s e marcação `is_stale` em cenários obsoletos. | E04 |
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

## 4. Provedores de LLM Suportados (`E07` / `E10`)
- **Experimento confirmatório (Dimensão 5 — `E10`):** Modelo único **Llama-3** (`temperature = 0.0`) via adapter compatível com API OpenAI/Ollama.
- **Desenvolvimento e testes integrados:** Suporte adicional via *adapter* para **Gemini 2.5 Flash** (`temperature = 0.0`, camada gratuita, chave enviada via header `x-goog-api-key`) e *stub* determinístico em testes automatizados (CI/TDD).

---

## 5. Rotas e Fluxos Reais do MVP (`Codigo/sistema/` — *Tática*)
- **Autenticação Local, OAuth 2.0 & Perfil (PostgreSQL 16):**
  - `POST /api/v1/auth/register` — Cadastro local com senha `bcrypt` (8–72 bytes) e papel global mínimo `AUDITOR` (qualquer campo `role` no payload é rejeitado com `400`, prevenindo elevação de privilégio `CWE-269`).
  - `POST /api/v1/auth/login` & `GET /api/v1/auth/me` — Autenticação JWT HS256 (`RFC 7519`) com verificação anti-timing e restauração completa da sessão (`avatar_data_url`, `github_username`, `github_connected`).
  - `GET /api/v1/auth/{github,google}/start` & `POST /api/v1/auth/{github,google}/exchange` — Fluxo OAuth 2.0 (`RFC 6749`) para login e vinculação de conta (`mode=login|connect`) protegido por `state` assinado com HMAC-SHA256, `nonce` de uso único, verificação `email_verified` e armazenamento criptografado do token GitHub com AES-256-GCM (`NIST SP 800-38D`).
  - `PATCH /api/v1/users/me` — Atualização de nome, vínculo GitHub e avatar validado por *magic bytes* (PNG/JPEG/WebP ≤ 1 MB) armazenado em `users.avatar_data_url` (tela `/profile`).
- **Descoberta GitHub, RBAC Derivado por Projeto & Workspace Anti-IDOR:**
  - `GET /api/v1/github/repositories` & `POST /api/v1/github/repositories/import` — Lista repositórios acessíveis pelo token OAuth do usuário e importa projetos derivando o papel *server-side* pelas permissões reais no GitHub (`admin`/`maintain` $\rightarrow$ `MANAGER`, `push`/`write` $\rightarrow$ `DEVELOPER`, `pull`/`triage` $\rightarrow$ `AUDITOR`).
  - `GET/POST /api/v1/projects`, `GET/POST /api/v1/projects/{id}/members` e `GET /api/v1/projects/{id}/github/collaborators` — Gestão de equipe por projeto (`project_members`) com suporte a convite/alteração de cargo por `email` ou pré-provisionamento por `github_username`, trava *Last-Manager* (`400` ao tentar rebaixar o último `MANAGER` do projeto) e modal estilizado de confirmação em `/projects/$projectId/team`.
  - `GET/POST /api/v1/projects/{id}/tasks`, `/dependencies`, `/simulations`, `/proposals`, `/draft-risks`, `/events`, `/audit-logs`, `/audit-anchors` — Todas as rotas verificam associação do usuário ao projeto (`403` anti-IDOR), retornam histograma real de 12 faixas na simulação Monte Carlo e persistem estado completo no PostgreSQL 16.
- **Integração GitHub Real & Webhooks Idempotentes:**
  - `PUT /api/v1/projects/{id}/github` — Salva repositório e credenciais criptografadas com AES-256-GCM em `project_github_integrations`.
  - `POST /api/v1/projects/{id}/github/sync` — Sincroniza *issues* reais do GitHub com proteção anti-SSRF (`CWE-918`) e anti-path-traversal (`CWE-22`), mapeando cada *issue* para um UUID v5 determinístico (`RFC 4122`) idempotente no PostgreSQL 16 e registrando eventos sanitizados (`github.sync`) e auditoria (`GITHUB_SYNC`).
  - `POST /api/v1/webhooks/github/{projectID}` — Receptor de *webhooks* com verificação HMAC-SHA256 em tempo constante e idempotência por `delivery_id` em `project_events`.
- **Assistente IA Governado:**
  - `POST /api/v1/projects/{id}/ai/analyze` — Executa síntese de status (`summary`), rascunho de riscos em quarentena (`draft_risk`) ou proposta *what-if* Categoria 2 (`what_if`) via adaptador multi-provedor (`Llama-3` compatível OpenAI/Ollama, `Gemini 2.5 Flash` com `responseMimeType: "application/json"` ou *stub* determinístico), aplicando sanitização NFKC em 5 estágios, *rate limit* (6/min), classificador *fail-closed* e verificador numérico pós-geração.
