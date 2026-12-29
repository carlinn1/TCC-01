# Auditoria de Problemas e Inconsistências da Monografia (`Docs/monografia/Main.tex`) — Consolidada

> **Escopo:** Levantamento técnico e registro de resolução das inconsistências de `Docs/monografia/Main.tex` e alinhamento com o estado consolidado do repositório `TCC-01` (`Codigo/sistema/` até a Issue `#36`, `Codigo/poc-engine/`, `Codigo/data/` e `CONSTRAINTS.md`).  
> **Nota de isolamento Overleaf:** Este arquivo reside intencionalmente em `Docs/` (e **não** em `Docs/monografia/`) para preservar a regra de isolamento verificada por `Codigo/checks/check_latex.py`.

---

## Status Geral (`P01` a `P07`)

| ID | Severidade | Problema Original | Status Atual & Evidência de Resolução |
| :--- | :--- | :--- | :--- |
| **P01** | Crítica | `check_numbers.py` falhava por ausência de `Codigo/data/poc_results.json` (ignorado no `.gitignore`) | **✅ RESOLVIDO** — Removido do `.gitignore`, regenerado via `cd Codigo/poc-engine && go run .` + `export_coverage.py` (`94,2%`) + `generate_figures.py` (`C6`) e validado por `check_numbers.py`. |
| **P02** | Alta | Contagem divergente de tabelas (`14` vs `18`) e migrações (`4` vs `7`) entre capítulos | **✅ RESOLVIDO** — Contagem real confirmada por inspeção SQL (`19 CREATE TABLE` em `001..008`) e unificada em `Main.tex` (Cap. 1, `tab:fronteira_tcc1_tcc2`, Seção 4.3 / `tab:esquema_er` em `longtable`, Cap. 6 / `tab:modulos_sistema`, Seção 7.4 e Apêndice B), `Docs/ARCHITECTURE.md` e `Docs/PRD.md`. |
| **P03** | Alta | Mistura de tempo verbal TCC1 vs. TCC2 em módulos já implementados | **✅ RESOLVIDO** — Harmonizadas Seções 2.6, 4.6, Cap. 5 / 5.7, 7.3 e `CONSTRAINTS.md` (`C4`), distinguindo os subsistemas já implementados e verificados em `Codigo/sistema/` das campanhas experimentais em larga escala (lote de 600 inferências Llama-3 com dupla rotulagem cega e *replay* de 10 *releases* do `cli/cli`). |
| **P04** | Média | Desatualização do Cap. 6 frente a OAuth exclusivo na UI, *soft delete*, notificações, leitura interna, catálogo IA, deploy Oracle Cloud e Auto-Sync `#36` | **✅ RESOLVIDO** — Cobertura explícita item a item nas Seções 6.2, 6.3, 6.4, 6.5 e Apêndice A (detalhada abaixo). |
| **P05** | Média | Ressalva aberta em `tab:repro` (linhas preenchidas apenas com 1 *worker*) | **✅ RESOLVIDO** — `Codigo/poc-engine/main.go` atualizado para exportar separadamente `w_1`, `w_4` e `w_16` e calcular $\Delta_{\max}$ dinamicamente (`0,000000`), removendo a ressalva na Seção 5.5. |
| **P06** | Baixa | Contagem fixa `(17 testes passando)` hardcoded na Seção 6.6 | **✅ RESOLVIDO** — Literal estático removido da Seção 6.6 de `Main.tex` em conformidade com `C2`. |
| **P07** | Baixa | Coerência de referências temporais (levantamento out. 2026 vs. cronograma 2027) | **✅ RESOLVIDO** — Mantidas as datas factuais do levantamento de mercado (`out. 2026`) e do calendário oficial CEPE/UnB (`01/03/2027` a `16/07/2027`) com separação transparente entre engenharia concluída e execução experimental. |

---

## Detalhamento de Cobertura do `P04` e Evoluções Recentes (`#29` a `#36`)

1. **Autenticação exclusivamente OAuth 2.0 na UI vs. rota de API (`#29`, `#30`):** documentado na Seção 6.2 e na `tab:modulos_sistema` que a interface web *Tática* opera exclusivamente via OAuth 2.0 (GitHub e Google) com sincronização automática do avatar do GitHub, mantendo `POST /api/v1/auth/register` (`bcrypt`, anti-*mass assignment*) restrita a testes automatizados de integração.
2. **Exclusão governada (*soft delete*) e ícone persistido (`005` e `008`, `#30`, `#33`):** documentados `deleted_at`/`deleted_by` com índice parcial único para reimportação limpa e `icon_data_url` ($\le 2$ MiB, validação anti-SVG/XSS) no PostgreSQL 16.
3. **Notificações, convite acadêmico de `AUDITOR` e trava do titular do repositório (`006`, `#31`, `#32`, `#33`):** documentadas a tabela `project_notifications` (convites automáticos na importação, aceitação/recusa/exclusão anti-IDOR por `recipient_id`), a dispensa de acesso no GitHub para convites de acompanhamento `AUDITOR` (mantendo `DEVELOPER`/`MANAGER` *fail-closed* `403`), a proteção imutável do dono do repositório (`is_repo_owner`) e a saída voluntária (`POST /leave`) para não-titulares.
4. **Fluxo GitHub completo, calibração PERT e Leitura Interna Segura (`007`, `#32`, `#34`, `#35`):** documentadas as 5 visões (`/activity`, `/estimates`, `/unlinked`, `/bottlenecks`, `/milestones`), preservação de estimativas calibradas, semântica `needs_estimate`/`is_partial`, vinculação transacional anti-IDOR e o modal `ActivityDetailDialog` com renderizador `SafeMarkdown` em React puro (zero `dangerouslySetInnerHTML`, truncamento de *patch* em 400 linhas e expurgo de comentários HTML, *trailers* pessoais, e-mails e JWTs).
5. **Catálogo/diagnóstico de IA e deploy contínuo (`#28`+, `DEC-2` preservada):** documentados na Seção 6.4 (`GET /ai/models` distinguindo modo *live* vs. *stub* e falhas de conectividade/cota) e na Seção 6.5 / Apêndice A (CI na `main` publicando em VM Ubuntu na Oracle Cloud), mantendo zero menções comerciais no Capítulo 3 (`Metodologia`) e no pacote `E10`.
6. **Auto-Sync Adaptativo do GitHub com `ETag` e contador regressivo (`#36`):** documentados na Seção 6.3, Seção 6.5 e Apêndice A a máquina de estados sob demanda (`IDLE` $\rightarrow$ `30 s` $\rightarrow$ `5 min` $\rightarrow$ `10 min` $\rightarrow$ `IDLE`), isolamento de `?background=1` e `GET /github/sync-status`, `If-None-Match` (`HTTP 304 Not Modified`), semáforo global (`MaxConcurrent = 4`), separação entre *rate limit* (`BACKOFF`) e `PAUSED_AUTH` (`last_error` sanitizado), sync manual `MANAGER`-only (`202` + cooldown `10 s` / `429`) e pílula `SyncStatusPill` com *Page Visibility API* e `tabular-nums`.
