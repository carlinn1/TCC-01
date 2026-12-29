# AGENTS.md — Constituição Operacional do Projeto TCC-01 (*Tática*)

## 1. Identidade do Projeto

- **Projeto:** `TCC-01` — **Tática** (*Gêmeo Digital Governado* para engenharia de software, UnB/FCTE).
- **Arquitetura Conceitual:** *Sombra Digital* na taxonomia de Kritzinger — sincronização unidirecional **real → virtual** (GitHub/Jira → `core-pm`), com **zero escrita automática** no GitHub ou repositórios externos.
- **Escopo:** PoC estocástica em Go ([Codigo/poc-engine/](Codigo/poc-engine/)) e serviços integrados + frontend do MVP ([Codigo/sistema/](Codigo/sistema/)), regidos por pesquisa científica reproduzível (DSRM).

## 2. Documentação Canônica (Fonte Única da Verdade)

Consulte as fontes abaixo antes de propor ou implementar alterações (*Link, Don't Duplicate*):

- **Monografia LaTeX:** [Docs/monografia/Main.tex](Docs/monografia/Main.tex)
- **Requisitos & Produto:** [Docs/PRD.md](Docs/PRD.md)
- **Arquitetura & Contratos:** [Docs/ARCHITECTURE.md](Docs/ARCHITECTURE.md)
- **Regras de Domínio & Governança:** [Docs/DIRETRIZES_DOMINIO.md](Docs/DIRETRIZES_DOMINIO.md)
- **Modelo de Ameaças (STRIDE):** [workspace/kb/THREAT_MODEL.md](workspace/kb/THREAT_MODEL.md)
- **Contrato Científico & Gates (C1–C9):** [CONSTRAINTS.md](CONSTRAINTS.md)
- **Ponte Multi-Agente Aegis:** [CLAUDE.md](CLAUDE.md) e [harness.config.json](harness.config.json)
- **Diagnóstico Auxiliar da Monografia:** [Docs/PROBLEMAS_MONOGRAFIA.md](Docs/PROBLEMAS_MONOGRAFIA.md)

## 3. Topologia Real do Repositório

| Caminho | Responsabilidade |
| :--- | :--- |
| [Codigo/poc-engine/](Codigo/poc-engine/) | Motor estocástico Monte Carlo em Go (PoC, CRN, benchmarks e testes analíticos). |
| [Codigo/sistema/](Codigo/sistema/) | Sistema integrado: [cmd/core-pm](Codigo/sistema/cmd/core-pm/), [cmd/sim-worker](Codigo/sistema/cmd/sim-worker/), [cmd/ai-agent](Codigo/sistema/cmd/ai-agent/), [internal/](Codigo/sistema/internal/), [migrations/](Codigo/sistema/migrations/), [experiments/](Codigo/sistema/experiments/) e [web/](Codigo/sistema/web/). |
| [Codigo/scripts/](Codigo/scripts/) | Scripts Python de extração, backtesting piloto, poder estatístico (`H1b`), cobertura e figuras. |
| [Codigo/checks/](Codigo/checks/) | Verificadores automatizados de números (`C2`) e integridade LaTeX/Overleaf (`C5`/`C9`). |
| [Codigo/data/](Codigo/data/) | Datasets e resultados JSON minimizados sem PII (LGPD). |
| [Docs/monografia/](Docs/monografia/) | Fonte LaTeX isolada para Overleaf (**proibido** adicionar `.md` ou `.txt` neste diretório). |
| [.agents/](.agents/) | Skills ([.agents/skills/](.agents/skills/)), regras ([.agents/rules/](.agents/rules/)) e scripts ([.agents/scripts/](.agents/scripts/)) do Aegis Harness. |

## 4. Invariantes Inegociáveis

- **Isolamento do `ai-agent`:** zero drivers SQL (`pgx`/`libpq`), sem rota em `core-net` e sem credenciais do banco ou GitHub ([Docs/ARCHITECTURE.md](Docs/ARCHITECTURE.md)).
- **Governança *fail-closed* no `core-pm`:** catálogo fechado de ações, retenção humana Cat. 2 com `base_state_version` → `STALE` e `draft_risks` em quarentena (máx. 3 por `state_version`, peso zero) ([Docs/DIRETRIZES_DOMINIO.md](Docs/DIRETRIZES_DOMINIO.md)).
- **Privacidade e *Allowlist* (`RNF02` / LGPD):** sanitização NFKC em 5 estágios + *spotlighting* (`<untrusted_git_metadata>`), zero código-fonte/PII ao LLM e zero PII em [Codigo/data/](Codigo/data/) e `project_events` ([workspace/kb/THREAT_MODEL.md](workspace/kb/THREAT_MODEL.md)).
- **Segurança Web/API (`RNF01`/`RNF04`):** anti-IDOR (`project_members`), trava *Last-Manager*, AES-256-GCM, anti-SSRF/anti-*path traversal*, CSP estrita, renderização texto puro e *zero mocks* em produção em [Codigo/sistema/web/](Codigo/sistema/web/) ([workspace/kb/THREAT_MODEL.md](workspace/kb/THREAT_MODEL.md)).
- **Auditoria Imutável (`RNF03`/CA2):** `UPDATE`/`DELETE` revogados + `pg_advisory_xact_lock` + cadeia SHA-256 + âncoras Ed25519 ([Docs/ARCHITECTURE.md](Docs/ARCHITECTURE.md)).
- **Motor Matemático e Ciência:** `Mix64`/`SplitMix64` + Kahan (`RNF08`), cobertura `>= 80%` e mediana `< 500 ms` (`C8`/`RNF06(i)`), fonte única de números (`C2`/`C6`), política `DEC-2` (Llama-3 `temperature=0.0` exclusivo na Metodologia/`E10`; Gemini apenas adaptador operacional no MVP) e isolamento Overleaf de [Docs/monografia/](Docs/monografia/) (zero `.md`/`.txt`) ([CONSTRAINTS.md](CONSTRAINTS.md)).

> Leia [CONSTRAINTS.md](CONSTRAINTS.md) antes de alterar código. Nunca enfraqueça suas regras ou gates para fazer uma alteração passar.

## 5. Integração com o Aegis Harness

- **Skills e Regras:** carregue sob demanda em [.agents/skills/](.agents/skills/) e [.agents/rules/](.agents/rules/) conforme o escopo da tarefa.
- **Orquestração e Gates:** use [.agents/scripts/blast-radius.mjs](.agents/scripts/blast-radius.mjs), [.agents/scripts/audit-verify.mjs](.agents/scripts/audit-verify.mjs) e [.agents/scripts/aegis-commit.mjs](.agents/scripts/aegis-commit.mjs); o mapeamento multi-agente e tiers está em [CLAUDE.md](CLAUDE.md) e [harness.config.json](harness.config.json).

## 6. Comandos de Verificação Multi-OS

> **Nota Multi-OS:** use `python3` no Linux/macOS ou `python` no Windows.

| Escopo Alterado | Comando de Verificação |
| :--- | :--- |
| Motor PoC (`Codigo/poc-engine/`) | `python3 Codigo/scripts/export_coverage.py` e `cd Codigo/poc-engine && go test -count=1 -run TestBenchmarkDispersion5Runs ./...` |
| Backend Go (`Codigo/sistema/`) | `cd Codigo/sistema && go test -count=1 ./...` |
| Frontend (`Codigo/sistema/web/`) | `cd Codigo/sistema/web && npm run lint && npm test && npm run build` |
| Dados, Piloto & Poder (`Codigo/scripts/`, `Codigo/data/`) | `python3 Codigo/scripts/extract_dataset.py --verify-local && python3 Codigo/scripts/pilot_backtesting.py && python3 Codigo/scripts/power_h1b.py` |
| Números & Monografia (`Docs/monografia/`) | `python3 Codigo/checks/check_numbers.py && python3 Codigo/checks/check_latex.py` |
| Encerramento Aegis (qualquer escopo) | `node .agents/scripts/audit-verify.mjs --prepare-review --plan <plano> --files "<csv>"` |
