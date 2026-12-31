# Diretrizes de Domínio — Gêmeo Digital Governado (TCC 2)

> **Fonte de Verdade:** Capítulos 2, 3 e 4 de [Docs/monografia/Main.tex](monografia/Main.tex).

---

## 1. Invariantes Matemáticos do Motor Estocástico
- **DAG Acíclico ($FS$):** Toda dependência é *Finish-to-Start*. Ciclos são rejeitados antes do `COMMIT` via ordenação topológica.
- **PERT-Beta ($\lambda = 4$ padrão):** Suporte $[t_o, t_p]$ com $0 < t_o \le t_m \le t_p$:
  - Caso não degenerado ($t_p > t_o$): $\alpha = 1 + \lambda(t_m-t_o)/(t_p-t_o)$, $\beta = 1 + \lambda(t_p-t_m)/(t_p-t_o)$.
  - Caso degenerado ($t_o = t_m = t_p$): massa pontual determinística de Dirac em $t_o$, variância $0$, zero `NaN`.
- **Reprodutibilidade & CRN:** Derivação hierárquica não comutativa (`Mix64` + FNV-1a 64-bit) segregada por prefixos `"TASK:<id>"`, `"RISK:<id>"` e `"LATENT:COMMON"` (cópula gaussiana $\rho \in [0, 1)$), com redução pós-barreira por soma compensada de Kahan.

---

## 2. Máquina de Estados de Eventos GitHub/CI e Progresso Híbrido ($c_i$)

| Evento GitHub/CI | Novo Estado | Regra de Progresso ($c_i$) e Efeito |
| :--- | :--- | :--- |
| `issues: assigned` ou 1º commit na branch | `IN_PROGRESS` | Registra $t_{\text{início}}$; $c_i = c_{\mathrm{chk}} \in [0;\, 0{,}75]$. |
| `issues: edited` (checkboxes `- [x]`) | `IN_PROGRESS` | $c_i = \min(0{,}75;\, n_{\mathrm{concl}}/n_{\mathrm{total}})$. |
| `pull_request: opened (draft=true)` | `IN_PROGRESS` | $c_i = \max(c_i;\, 0{,}50)$. |
| `pull_request: opened / ready_for_review` | `IN_REVIEW` | $c_i = \max(c_i;\, c_{\mathrm{rev}})$, padrão $c_{\mathrm{rev}} = 0{,}80$ configurável. |
| `pull_request: closed (merged=true)` | `DONE` | $c_i = 1{,}0$; consolida $d_i^{\mathrm{real}} = t_{\mathrm{merge}} - t_{\text{início}}$. |
| `pull_request: closed (merged=false)` | `IN_PROGRESS` | Reverte para `IN_PROGRESS`, reduz $c_i = \min(c_i;\, 0{,}50)$, registra `PR_ABANDONED`. |
| `issues: closed (completed)` | `DONE` | $c_i = 1{,}0$ se não houver PR pendente. |
| `issues: closed (not_planned / duplicate)` | `CANCELLED` | Desativa tarefa ($d_i = 0$ após Cat. 2); **nunca** conta na vazão entregue. |
| `issues: reopened` | `IN_PROGRESS` | $c_i = \min(c_i;\, 0{,}50)$; descarta término anterior e recalcula rede. |
| `check_suite / workflow_run: failure` | Mantém estado | Registra `CI_FAILURE`; $c_i$ inalterado; dispara recálculo e alerta se $\mathrm{IC}_i > 20\%$. |

### Sincronização REST de Status Nativo de Issues e Sub-issues

Na sincronização REST (`/repos/{owner}/{repo}/issues`), o `githubsync` complementa a tabela acima interpretando o campo nativo `status` (`name` e `category`) e `sub_issues_summary` de forma *fail-closed* com o `c_rev` do projeto (faixa válida $[0{,}50;\, 0{,}95]$, padrão $0{,}80$):

- **`Draft` / `Backlog` / `Todo` (`backlog`, `unstarted`):** `TODO` com $c_i = 0{,}0$.
- **`In progress` (`started` / `doing` / `active`):** `IN_PROGRESS` com $c_i = \max(0{,}25;\, \min(0{,}75;\, r_{\mathrm{trab}}))$, onde $r_{\mathrm{trab}}$ combina checkboxes Markdown e `sub_issues_summary` (`completed` limitado a $[0;\, \text{total}]$ quando $\text{total} > 0$).
- **`In review` (`review`, `code review`, `qa`, `testing` — precedência sobre `started`):** `IN_REVIEW` com $c_i = \max(r_{\mathrm{trab}};\, c_{\mathrm{rev}})$.
- **`Not planned` / `Duplicate` / `Cancelled` (precedência sobre `completed`):** `CANCELLED` com $c_i = 0{,}0$.
- **`Done` (`completed`):** `DONE` com $c_i = 1{,}0$.
- **Fallback (sem `status` nativo ou rótulo desconhecido):** se a issue estiver fechada, aplica `CANCELLED` (`not_planned`/`duplicate`) ou `DONE`; se aberta, aplica `IN_PROGRESS` com $c_i = \min(0{,}75;\, r_{\mathrm{trab}})$ quando há ao menos um item concluído ou `TODO` ($c_i = 0{,}0$) caso contrário.

---

## 3. Catálogo Estático de Governança de IA (*Fail-Closed*)

| `action_type` | Categoria | Regra Determinística no Servidor |
| :--- | :---: | :--- |
| `GENERATE_STATUS_SUMMARY` | 1 (Autônoma) | Verificação numérica ($\pm 0{,}05$ p/ 1 casa; $\pm 0{,}01$ p/ 2 casas) + *rate limit*. |
| `CREATE_DRAFT_RISK` | 1 (Autônoma) | Grava em `draft_risks` (cota atômica máx. 3 por `state_version` via `SELECT ... FOR UPDATE`, peso zero no simulador, expira em $\Delta v > 5$ ou 7 dias). |
| `REQUEST_SCENARIO_SIMULATION` | 1 (Autônoma) | Cota de 2 cenários *what-if* por ciclo; persiste apenas em `simulation_scenarios`. |
| `UPDATE_TASK_ESTIMATES` | 2 (Restrita) | Exige `0 < t_o <= t_m <= t_p`; fila humana com $\Delta\bar{F}/\Delta P_{50}/\Delta P_{85}/\Delta P_{95}/\Delta\mathrm{IC}_i$ (CRN); emite `UNVERIFIED_ESTIMATE_SHIFT_WARNING` se $|\Delta t_m|$ ou $|\Delta t_p| > 30\%$ sem evento empírico na allowlist (`CI_FAILURE`, `PR_ABANDONED`, `ISSUE_CANCELLED`, `PR_MERGED` em 7 dias); deriva acumulada $> \pm 20\%$ do $P_{85}$ exige dupla confirmação e justificativa $\ge 10$ chars. |
| `MODIFY_DEPENDENCY_GRAPH` | 2 (Restrita) | Validação de DAG acíclico no enfileiramento e dentro da transação de aprovação (cíclicos descartados imediatamente com `SECURITY_POLICY_VIOLATION`) + fila humana. |
| `ACTIVATE_OR_MITIGATE_RISK` | 2 (Restrita) | Promoção de `draft_risks` (`PROMOTED`, Opção A) ou alteração de risco existente executa `CompareCRN` fora da tx e enfileira proposta Cat. 2 (`422` sem `BASELINE`); tabela `risks` só recebe mutação na aprovação humana final. |
| `UPDATE_PROJECT_BASELINE` | 2 (Restrita) | Dupla confirmação expressa do Gerente e justificativa própria no log. |
| **Qualquer outro / fora do Schema** | **Inválida** | **Negação imediata (`REJECTED`)**, zero mutação, alerta e `SECURITY_POLICY_VIOLATION` em `audit_logs`. |

---

## 4. Regras de Concorrência Otimista e Segregação Visual
- Toda aprovação Cat. 2 executa `WHERE id = $1 AND base_state_version = current_state_version`; se a versão avançou, a proposta vira `STALE` e exige nova simulação.
- A interface mínima exibe apenas *diff* exato + deltas CRN calculados pelo motor; `raw_rationale_unverified` permanece recolhido por padrão e renderizado exclusivamente como texto puro.

---

## 5. Fronteira de Escrita Humana em GitHub Projects v2 (`#19`)
- A sincronização automatizada GitHub/CI → `core-pm` permanece estritamente uma **Sombra Digital** (zero escrita externa pela IA ou pelo simulador).
- A criação/vinculação de quadros, adição de itens e movimentação de cartões em **GitHub Projects v2** (`/projects/$projectId/boards`) são operações **exclusivamente manuais e humanas**, sujeitas a RBAC por projeto (`MANAGER` cria/vincula; `MANAGER`/`DEVELOPER` adicionam e movem; `AUDITOR` apenas lê), token pessoal OAuth com escopo `project` (obtido apenas em `mode=connect`) em toda escrita e registro `GITHUB_BOARD_*` em `audit_logs` sem PII ou tokens.

---

## 6. Semântica de Simulação Probabilística e Cópula (`Issue #6`)
- **`P(F ≤ meta)` (`prob_target`):** frequência simulada em `[0, 1]` de iterações com término `F^(k) <= target_days + 1e-9` (exibida em `%` na UI).
- **Correlação (`correlation_rho`):** `ρ ∈ [0, 0.99]` aplica cópula gaussiana equicorrelacionada (`O(M)`) mantendo marginais PERT-Beta exatas via inversão híbrida Newton-Bisseção; `CompareCRN` herda obrigatoriamente `seed`, `iterations`, `target_days` e `correlation_rho` do baseline.
- **Cenário `is_stale` e anti-*poison pill*:** se `state_version` avançar durante o cálculo no `sim-worker`, o cenário é salvo com `is_stale = TRUE` e `alerts = []`. Jobs travados sem *heartbeat* (`COALESCE(heartbeat_at, started_at) > 5 min`) voltam para `QUEUED` até `MAX_ATTEMPTS = 3`; acima disso são marcados `FAILED`.

---

## 7. Invariantes de Webhooks e `CI_FAILURE` (Issue `#7`)
- **`CI_FAILURE` sem tarefa vinculada** permanece em nível de projeto (`task_id = NULL`), nunca cria tarefa *stub* com PERT fictício e nunca aciona `draft_risk` (a coluna `draft_risks.task_id` é `NOT NULL`).
- **`CI_FAILURE` não altera `state_version` nem dispara re-simulação** (preserva alertas `RF12` vigentes e evita re-simulações bit-idênticas). O gatilho condicional ao `ai-agent` apenas sugere `draft_risk` em quarentena (peso zero), fixado ao `task_id` do PR em falha, nunca alterando linha de base automaticamente.
- **Preservação de calibração e dono:** `ApplyGitEvent` muta apenas `status`, `progress_c` e `updated_at`, mantendo `t_o, t_m, t_p` e `needs_estimate` intactos. Remoções `member:removed` vindas do GitHub respeitam *Last-Manager* e preservam `is_repo_owner` até transferência explícita.
