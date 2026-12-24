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

## 5. Rotas e Fluxos Reais do MVP (`Codigo/sistema/`)
- **Autenticação & Perfil (PostgreSQL 16):**
  - `POST /api/v1/auth/register` — Cadastro com escolha de papel (`MANAGER`, `DEVELOPER`, `AUDITOR`) e senha `bcrypt` (8–72 bytes).
  - `POST /api/v1/auth/login` & `GET /api/v1/auth/me` — Autenticação JWT HS256 com verificação anti-timing.
  - `PATCH /api/v1/users/me` — Atualização de nome, cargo e avatar validado por *magic bytes* (PNG/JPEG/WebP ≤ 1 MB) armazenado em `users.avatar_data_url` (tela `/profile`).
- **Projetos, Membros & Workspace Anti-IDOR:**
  - `GET/POST /api/v1/projects`, `GET/POST /api/v1/projects/{id}/members` (convites por projeto em `project_members`).
  - `GET /api/v1/projects/{id}/tasks`, `/dependencies`, `/simulations`, `/audit-logs`, `/audit-anchors` — Todos verificam associação de membro ao projeto (`403` fora do escopo).
- **Integração GitHub Real (Criptografada):**
  - `PUT /api/v1/projects/{id}/github` — Salva repositório e PAT/secret criptografados com AES-256-GCM em `project_github_integrations`.
  - `POST /api/v1/projects/{id}/github/sync` — Sincroniza *issues* reais do GitHub com proteção anti-SSRF e anti-path-traversal.
- **Assistente IA Governado:**
  - `POST /api/v1/projects/{id}/ai/analyze` — Executa síntese de status, rascunho de riscos ou proposta *what-if* passando por sanitização em 5 estágios, rate limit (6/min) e classificador *fail-closed* (aba `/projects/$projectId/assistant` renderizada em texto puro).
