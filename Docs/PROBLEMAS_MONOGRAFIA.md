# Auditoria de Problemas e Inconsistências da Monografia (`Docs/monografia/Main.tex`)

> **Escopo:** Levantamento técnico das inconsistências internas em `Docs/monografia/Main.tex` e desalinhamentos em relação ao estado atual do repositório `TCC-01` (`Codigo/sistema/`, `Codigo/poc-engine/`, `Codigo/data/` e `CONSTRAINTS.md`).  
> **Nota de isolamento Overleaf:** Este arquivo reside intencionalmente em `Docs/` (e **não** em `Docs/monografia/`) para preservar a regra de isolamento verificada por `Codigo/checks/check_latex.py`, que proíbe arquivos `.md`/`.txt` na pasta compilável da monografia.

---

## Resumo Executivo

- **Integridade sintática LaTeX/BibTeX (`check_latex.py`):** **OK** — 82 `\label`s verificados, 72/72 entradas BibTeX citadas (0 órfãs, 0 indefinidas), Resumo PT com 226 palavras ($\le 250$) e Abstract EN com 207 palavras ($\le 250$).
- **Principais problemas encontrados:** 1 quebra de gate automatizado (`check_numbers.py`), 2 inconsistências de alta severidade (contagem divergente de tabelas/migrações SQL e mistura de tempo verbal TCC1 vs. TCC2), 2 problemas de média severidade (fluxo de autenticação/features recentes e ressalva aberta em `tab:repro`) e 2 pontos de baixa severidade.

---

## 1. Severidade Crítica / Alta

### P01 — Quebra do gate automatizado `check_numbers.py` (`poc_results.json` ausente)
- **Severidade:** Crítica (quebra a restrição **C2** de `CONSTRAINTS.md`).
- **Evidência:** Ao executar `python3 Codigo/checks/check_numbers.py`, ocorre:
  ```text
  FileNotFoundError: [Errno 2] No such file or directory: '.../Codigo/data/poc_results.json'
  ```
- **Situação atual:** `Codigo/data/` contém apenas `dataset_backtesting.json`, `pilot_backtesting_results.json` e `power_h1b_results.json`; o arquivo `Codigo/data/poc_results.json` (referenciado no Apêndice B e em `CONSTRAINTS.md`) não está presente.
- **Ação recomendada:** Executar `cd Codigo/poc-engine && go run .` para regenerar `Codigo/data/poc_results.json` (e verificar sincronia com `Docs/monografia/resultados_poc.tex` e `tabelas/*.tex`) e validar com `python3 Codigo/checks/check_numbers.py`.

---

### P02 — Contagem divergente de tabelas e migrações SQL no PostgreSQL 16
- **Severidade:** Alta (contradição interna entre capítulos e divergência frente ao código em `Codigo/sistema/migrations/`).
- **Inconsistências encontradas em `Docs/monografia/Main.tex`:**
  - **Cita "14 tabelas":**
    - Linha 303 (Cap. 1 — Objetivos Específicos)
    - Linha 334 (Tabela 2 — `tab:fronteira_tcc1_tcc2`)
    - Linhas 864–883 (Seção 4.3 — Modelo de Dados / Tabela `tab:esquema_er`)
    - Linha 1468 (Seção 7.4 — Limitações Declaradas)
  - **Cita "18 tabelas" e "7 migrações (`migrations/001..007`)":**
    - Linha 1245 (Cap. 6 — Tabela `tab:modulos_sistema`)
    - Linha 1268 (Seção 6.3 — Sincronização Idempotente e Persistência PostgreSQL 16)
  - **Cita "4 migrações (`migrations/001..004`)":**
    - Linha 1508 (Apêndice B — Estrutura do Repositório)
- **Realidade verificada em `Codigo/sistema/migrations/`:**
  - Existem **8 arquivos de migração** (`001` a `008`) criando **19 tabelas relacionais**:
    - `001_initial_schema.sql` (11): `projects`, `tasks`, `dependencies`, `project_events`, `risks`, `draft_risks`, `simulation_jobs`, `simulation_scenarios`, `ai_proposals`, `audit_logs`, `audit_anchors`
    - `002_audit_triggers_and_roles.sql`: triggers/roles de auditoria
    - `003_users_and_integrations.sql` (3): `users`, `project_members`, `project_github_integrations`
    - `004_oauth_and_github_connections.sql`: colunas OAuth 2.0
    - `005_project_soft_delete.sql`: exclusão lógica governada de projetos
    - `006_notifications.sql` (1): `project_notifications` *(omitida na contagem de 18 tabelas no Cap. 6)*
    - `007_github_entities.sql` (4): `github_pull_requests`, `github_commits`, `ci_runs`, `github_sync_cursors`
    - `008_project_icon.sql`: ícone persistido de projeto
- **Ação recomendada:** Unificar a contagem para **19 tabelas** e **8 migrações (`001..008`)** em todos os capítulos (Cap. 1, Tabela 2, Seção 4.3 / `tab:esquema_er`, Cap. 6 / `tab:modulos_sistema`, Seção 7.4 e Apêndice B), além de atualizar `Docs/ARCHITECTURE.md`.

---

### P03 — Mistura de tempo verbal e estágio de entrega (TCC1 vs. TCC2)
- **Severidade:** Alta (prejudica a coerência narrativa da monografia consolidada).
- **Evidências em `Docs/monografia/Main.tex`:**
  - **Linha 510 (Seção 2.6 — Matriz Comparativa de Ferramentas):** afirma *"estágio atual do projeto (conclusão do TCC1)"* e diz que a tabela distingue módulos *"Verificados na PoC (TCC1)"* de *"Especificados (TCC1) / Implementação (TCC2)"* — porém a própria Tabela `tab:ferramentas` logo abaixo já lista todos os módulos como **`Implementado (sistema/)`**.
  - **Linha 1038 (Seção 4.6 — Trilha de Auditoria):** afirma *"A cadeia, a ancoragem e o procedimento de verificação serão implementados e avaliados no TCC2"*, contradizendo o Cap. 6 (onde `internal/audit` já está implementado e testado).
  - **Linha 1201 (Seção 5.6) e Linha 1215 (Seção 5.7):** tratam o uso dos deltas CRN no cartão de aprovação (`RF09`) como *"previsto para o TCC2"*, embora o Cap. 6 já o apresente implementado.
  - **Linha 1455 (Seção 7.3 — Matriz de Riscos):** afirma que *"o isolamento fail-closed e a auditoria encadeada estão apenas especificados no TCC1 e serão implementados e testados no TCC2"*, novamente contradizendo o Cap. 6.
  - **Documento auxiliar (`CONSTRAINTS.md`, regra C4):** ainda declara *"Não implementar o sistema web integrado no TCC1"*, desatualizado frente ao estado consolidado do repositório.
- **Ação recomendada:** Definir explicitamente o corte temporal da versão da monografia (TCC1 puro vs. TCC2 consolidado) e harmonizar os tempos verbais em todas as seções, separando com precisão o que já está implementado e testado (`Codigo/sistema/`) do que ainda aguarda execução experimental em larga escala (lote de 600 chamadas Llama-3 em GPU, dupla rotulagem cega $\kappa$ de Cohen e *replay* completo de 10 *releases* do `cli/cli`).

---

## 2. Severidade Média

### P04 — Desatualização do Cap. 6 frente a evoluções recentes do sistema *Tática*
- **Severidade:** Média.
- **Evidências:**
  - **Autenticação local vs. OAuth exclusivo na UI:** A Seção 6.2 (`Main.tex:1255`) e a Tabela `tab:modulos_sistema` (`Main.tex:1238`) descrevem o cadastro local (`POST /api/v1/auth/register` com `bcrypt`) como fluxo principal de criação de conta. No repositório atual (commit `b51128d`), o cadastro local foi removido da interface web (deixando o login do usuário exclusivamente via OAuth 2.0 GitHub ou Google na UI, mantendo a rota `POST /api/v1/auth/register` no *backend* para cobertura de testes/API).
  - **Funcionalidades implementadas não documentadas no Cap. 6:**
    - Exclusão governada (*soft delete*) de projetos (`005_project_soft_delete.sql`, commit `7441811`);
    - Sistema de notificações e convites de equipe (`006_notifications.sql`, tabela `project_notifications`, commits `7441811` e `6b4c62c`);
    - Leitura interna formatada de *issues*, PRs, *commits* e execuções de CI na aba de atividades (commit `aff99ca`);
    - Seleção de provedor de IA com diagnóstico de falhas (commit `1e44d40`) e publicação em ambiente Oracle Cloud com CI na `main` (commit `fdf78b4`).
- **Ação recomendada:** Atualizar as Seções 6.2, 6.3 e 6.5 (e `Docs/PRD.md`) para refletir com fidelidade o fluxo atual de autenticação na UI vs. API e as funcionalidades consolidadas.

---

### P05 — Ressalva em aberto na Tabela de Reprodutibilidade (`tab:repro`)
- **Severidade:** Média (fragilidade metodológica facilmente corrigível).
- **Evidência:** Na Seção 5.5 (`Main.tex:1127-1142`), o texto registra explicitamente:
  > *"O gerador atual preenche as três linhas dessa tabela com os valores de 1 worker."*
- **Ação recomendada:** Ajustar `Codigo/poc-engine/main.go` para executar efetivamente e exportar separadamente as medições de 1, 4 e 16 *workers* em `Docs/monografia/tabelas/tab_reprodutibilidade.tex` (calculando $\Delta_{\max}$ a partir das três execuções reais) e remover a ressalva do texto.

---

## 3. Severidade Baixa / Melhorias

### P06 — Número de testes hardcoded no texto do Cap. 6
- **Severidade:** Baixa.
- **Evidência:** A Seção 6.6 (`Main.tex:1330`) afirma literalmente *"a suíte automatizada Vitest (17 testes passando)"*. Esse valor estático tende a divergir à medida que novos testes do *frontend* são adicionados, em desacordo com o princípio de fonte única de números (**C2**).
- **Ação recomendada:** Substituir por descrição sem número fixo (ou exportar automaticamente via macro em `resultados_verificacao.tex`).

### P07 — Coerência de datas e referências temporais
- **Severidade:** Baixa.
- **Evidência:** A Seção 2.6 (`Main.tex:510`) fixa o levantamento de mercado em *"outubro de 2026"*, a capa/folha de rosto trazem **2026**, e o Cap. 7 (`Main.tex:1367`) projeta a execução do TCC2 de `01/03/2027` a `16/07/2027`. Caso o documento passe a servir como versão final do TCC2 em 2027, será necessário revisar as datas de capa, folha de aprovação, fontes das figuras (`2026`) e o tempo verbal do cronograma.
