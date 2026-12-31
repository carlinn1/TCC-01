import { useEffect, useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import {
  AlertTriangle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  CircleGauge,
  Github,
  Play,
  RefreshCw,
  ShieldCheck,
  TriangleAlert,
} from "lucide-react";
import { z } from "zod";
import { toast } from "sonner";
import {
  PageHeader,
  EmptyState,
  ProgressBar,
  TaskStatusBadge,
  showError,
} from "@/components/common";
import { CiFailureAlerts } from "@/components/ci-failure-alerts";
import { DistributionChart } from "@/components/distribution-chart";
import { SimulationHistory } from "@/components/simulation-history";
import { NewDependencyDialog, NewTaskDialog } from "@/components/project-dialogs";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ApiError, apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import { formatDateTime, formatNumber, taskStatusLabels } from "@/lib/format";
import {
  filterAndSortTasks,
  type TaskSortDir,
  type TaskSortField,
  type TaskStatusFilter,
} from "@/lib/task-sorting";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/projects/$projectId/")({
  validateSearch: z.object({
    page: z.coerce.number().optional(),
    limit: z.coerce.number().optional(),
    sort: z.enum(["issue", "progress", "criticality", "status"]).catch("issue").optional(),
    dir: z.enum(["asc", "desc"]).catch("asc").optional(),
    status: z
      .enum(["ALL", "TODO", "IN_PROGRESS", "IN_REVIEW", "DONE", "CANCELLED"])
      .catch("ALL")
      .optional(),
  }),
  head: () => ({
    meta: [
      { title: "Dashboard tático · Tática" },
      {
        name: "description",
        content:
          "CPM, PERT-Beta, Monte Carlo, alertas determinísticos e caminho crítico do projeto.",
      },
      { property: "og:title", content: "Dashboard tático · Tática" },
      {
        property: "og:description",
        content: "Analise a margem P85 e o caminho crítico do projeto.",
      },
      { property: "og:type", content: "website" },
      { name: "twitter:card", content: "summary_large_image" },
    ],
  }),
  component: DashboardPage,
});

const LOW_PROB_TARGET_THRESHOLD = 0.5;

function EmptyTasksState({
  statusFilter,
  onClearFilter,
}: {
  statusFilter: TaskStatusFilter;
  onClearFilter: () => void;
}) {
  return (
    <div className="flex flex-col items-center gap-3">
      <span>
        {statusFilter !== "ALL"
          ? `Nenhuma tarefa encontrada com o status "${taskStatusLabels[statusFilter]}".`
          : "Nenhuma tarefa cadastrada neste projeto."}
      </span>
      {statusFilter !== "ALL" && (
        <Button variant="outline" size="sm" onClick={onClearFilter}>
          Limpar filtro
        </Button>
      )}
    </div>
  );
}

function MetricCard({
  label,
  value,
  suffix = "d.u.",
  detail,
  featured = false,
  danger = false,
}: {
  label: string;
  value: string;
  suffix?: string;
  detail: string;
  featured?: boolean;
  danger?: boolean;
}) {
  return (
    <div
      className={cn("rounded-xl border bg-card p-4", featured && "border-primary/35 bg-accent/25")}
    >
      <div className="text-[10px] font-medium uppercase tracking-[0.08em] text-muted-foreground">
        {label}
      </div>
      <div
        className={cn(
          "mt-3 font-mono text-[25px] font-semibold tracking-[-0.055em]",
          danger && "text-destructive",
        )}
      >
        {value}
        <span className="ml-1 text-[10px] font-normal tracking-normal text-muted-foreground">
          {suffix}
        </span>
      </div>
      <div className="mt-1 truncate text-[10px] text-muted-foreground" title={detail}>
        {detail}
      </div>
    </div>
  );
}

function DashboardPage() {
  const { projectId } = Route.useParams();
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const { state, session, runSimulation, runningSimulationId, loadProjectDetails } = useDemo();
  const [syncingGitHub, setSyncingGitHub] = useState(false);
  const [syncCooldownSec, setSyncCooldownSec] = useState(0);
  const project = state.projects.find((item) => item.id === projectId);
  const canManualSync = (project?.userRole ?? session?.role) === "MANAGER";

  useEffect(() => {
    if (syncCooldownSec <= 0) return;
    const t = window.setTimeout(() => setSyncCooldownSec((prev) => Math.max(0, prev - 1)), 1000);
    return () => window.clearTimeout(t);
  }, [syncCooldownSec]);
  const tasks = state.tasks.filter((task) => task.projectId === projectId);
  const sortBy: TaskSortField = search.sort ?? "issue";
  const sortDir: TaskSortDir = search.dir ?? "asc";
  const statusFilter: TaskStatusFilter = search.status ?? "ALL";
  const sortedTasks = filterAndSortTasks(tasks, { statusFilter, sortBy, sortDir });
  const page = Math.max(1, search.page ?? 1);
  const limit = [5, 10, 20].includes(search.limit ?? 20) ? (search.limit ?? 20) : 20;
  const pageCount = Math.max(1, Math.ceil(sortedTasks.length / limit));
  const safePage = Math.min(page, pageCount);
  const visibleTasks = sortedTasks.slice((safePage - 1) * limit, safePage * limit);
  if (!project) return null;
  const scenario = project.scenario;
  const running = runningSimulationId === project.id;

  const simulate = async () => {
    try {
      await runSimulation(project.id);
      toast.success("Simulação concluída sobre o estado atual do projeto.");
    } catch (error) {
      showError(error);
    }
  };

  const syncGitHubNow = async () => {
    if (isMockMode || !project || !canManualSync || syncCooldownSec > 0) return;
    setSyncingGitHub(true);
    try {
      const res = await apiRequest<{ sync_status?: string; message?: string }>(
        `/api/v1/projects/${project.id}/github/sync`,
        { method: "POST" },
      );
      if (res.sync_status === "SYNCING") {
        toast.info(res.message ?? "Sincronização já em andamento.");
      } else {
        await loadProjectDetails(project.id);
        setSyncCooldownSec(10);
        toast.success("Repositório GitHub sincronizado com sucesso.");
      }
    } catch (error) {
      if (error instanceof ApiError && error.status === 429) {
        const wait = error.retryAfterSeconds ?? 10;
        setSyncCooldownSec(wait);
        toast.info(`Aguarde ${wait}s antes de sincronizar novamente.`);
      } else {
        showError(error);
      }
    } finally {
      setSyncingGitHub(false);
    }
  };

  return (
    <>
      <PageHeader
        eyebrow={`${project.code} · Dashboard tático`}
        title={project.name}
        description={`Meta contratual de ${formatNumber(project.targetDays)} dias úteis · ${project.description}`}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {!isMockMode && canManualSync && (
              <Button
                variant="outline"
                onClick={syncGitHubNow}
                disabled={syncingGitHub || syncCooldownSec > 0}
              >
                <Github className="h-4 w-4" />
                {syncingGitHub
                  ? "Sincronizando…"
                  : syncCooldownSec > 0
                    ? `Aguarde ${syncCooldownSec}s`
                    : "Sincronizar GitHub"}
              </Button>
            )}
            <Button onClick={simulate} disabled={running}>
              {running ? <RefreshCw className="animate-spin" /> : <Play />}
              {running ? "Processando simulação…" : "Executar nova simulação"}
            </Button>
          </div>
        }
      />
      <div className="mb-5 flex flex-wrap items-center gap-2 rounded-xl border bg-card px-4 py-3 text-[11px]">
        <span className="rounded-md bg-secondary px-2 py-1 font-mono text-[10px]">
          state_version: <strong>v{project.stateVersion}</strong>
        </span>
        <span className="rounded-md bg-secondary px-2 py-1 font-mono text-[10px]">
          baseline_version: <strong>v{project.baselineVersion}</strong>
        </span>
        <span className="mx-1 h-4 w-px bg-border" />
        <span className="flex items-center gap-1.5 text-muted-foreground">
          <Github className="h-3.5 w-3.5" />
          {project.repository}
        </span>
        <span className="flex items-center gap-1.5 text-success">
          <span className="h-1.5 w-1.5 rounded-full bg-success" />
          Sincronizado · {formatDateTime(project.lastSyncAt)}
        </span>
      </div>
      {scenario?.isStale && (
        <div className="mb-5 flex flex-col gap-3 rounded-xl border border-warning/35 bg-warning-soft p-4 text-warning sm:flex-row sm:items-center">
          <AlertTriangle className="h-5 w-5 shrink-0" />
          <div className="flex-1">
            <div className="text-sm font-semibold">O cenário simulado está desatualizado</div>
            <p className="mt-1 text-xs leading-5">
              A última simulação usou state_version v{scenario.simulatedStateVersion}, mas o projeto
              está em v{project.stateVersion}. Os quantis abaixo não representam o estado atual.
            </p>
          </div>
          <Button
            variant="outline"
            size="sm"
            onClick={simulate}
            disabled={running}
            className="border-warning/30 bg-card"
          >
            Recalcular cenário
            <ArrowRight />
          </Button>
        </div>
      )}
      <CiFailureAlerts alerts={project.ciAlerts ?? []} />
      {!scenario ? (
        <EmptyState
          icon={<CircleGauge className="h-5 w-5" />}
          title="Nenhum cenário simulado"
          description={
            tasks.length
              ? "Execute a primeira simulação para obter os quantis e alertas do projeto."
              : "Adicione tarefas à WBS antes de executar a primeira simulação Monte Carlo."
          }
          action={
            tasks.length ? (
              <Button onClick={simulate} disabled={running}>
                <Play />
                Executar primeira simulação
              </Button>
            ) : (
              <NewTaskDialog projectId={project.id} nextKey={101 + tasks.length} />
            )
          }
        />
      ) : (
        <>
          <section
            className="mb-5 grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6"
            aria-label="Quantis do motor Monte Carlo"
          >
            <MetricCard
              label="CPM determinístico"
              value={formatNumber(scenario.tCpm)}
              detail={`T CPM · estado v${scenario.simulatedStateVersion}`}
            />
            <MetricCard
              label="Média estocástica"
              value={formatNumber(scenario.meanF)}
              detail={`F̄ ± ${formatNumber(scenario.mcseMean, 3)} MCSE`}
            />
            <MetricCard
              label="Mediana"
              value={formatNumber(scenario.p50)}
              detail="P50 · 50% dos cenários"
            />
            <MetricCard
              label="Margem tática P85"
              value={formatNumber(scenario.p85)}
              detail={`Meta: ${formatNumber(project.targetDays)} d.u. · ${scenario.p85 > project.targetDays ? "acima" : "dentro"}`}
              featured
              danger={scenario.p85 > project.targetDays}
            />
            <MetricCard
              label="Cenário conservador"
              value={formatNumber(scenario.p95)}
              detail="P95 · cauda de risco"
            />
            <MetricCard
              label="P(F ≤ meta)"
              value={scenario.probTarget !== undefined ? formatNumber(scenario.probTarget * 100, 1) : "—"}
              suffix={scenario.probTarget !== undefined ? "%" : ""}
              detail={`Chance de cumprir ${formatNumber(project.targetDays)} d.u.`}
              danger={scenario.probTarget !== undefined && scenario.probTarget < LOW_PROB_TARGET_THRESHOLD}
            />
          </section>
          <div className="mb-6 grid gap-5 xl:grid-cols-[minmax(0,1.65fr)_minmax(300px,0.75fr)]">
            <section className="min-w-0 rounded-xl border bg-card p-5">
              <div className="mb-5 flex items-start justify-between gap-4">
                <div>
                  <h2 className="text-sm font-semibold">Distribuição do término</h2>
                  <p className="mt-1 text-[11px] text-muted-foreground">
                    Histograma e probabilidade acumulada de conclusão
                  </p>
                </div>
                <span className="rounded-md bg-secondary px-2 py-1 font-mono text-[9px] text-muted-foreground">
                  PERT-Beta + CRN
                </span>
              </div>
              <DistributionChart scenario={scenario} targetDays={project.targetDays} />
            </section>
            <section className="rounded-xl border bg-card p-5">
              <div className="mb-4 flex items-center justify-between">
                <div>
                  <h2 className="text-sm font-semibold">Alertas determinísticos</h2>
                  <p className="mt-1 text-[11px] text-muted-foreground">RF12 · regras do motor</p>
                </div>
                <span className="grid h-8 w-8 place-items-center rounded-lg bg-danger-soft text-destructive">
                  <TriangleAlert className="h-4 w-4" />
                </span>
              </div>
              <div className="space-y-3">
                {scenario.alerts.length ? (
                  scenario.alerts.map((alert) => (
                    <div
                      key={alert.id}
                      className={cn(
                        "rounded-lg border p-3",
                        alert.severity === "critical"
                          ? "border-destructive/20 bg-danger-soft"
                          : "border-warning/20 bg-warning-soft",
                      )}
                    >
                      <div
                        className={cn(
                          "flex items-start gap-2 text-xs font-semibold",
                          alert.severity === "critical" ? "text-destructive" : "text-warning",
                        )}
                      >
                        <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        {alert.title}
                      </div>
                      <p className="mt-2 text-[11px] leading-5 text-muted-foreground">
                        {alert.description}
                      </p>
                      <div className="mt-2 font-mono text-[8px] uppercase tracking-wider text-muted-foreground">
                        {alert.type}
                      </div>
                    </div>
                  ))
                ) : (
                  <div className="rounded-lg border border-success/20 bg-success-soft p-4 text-xs text-success">
                    <CheckCircle2 className="mb-2 h-4 w-4" />
                    Nenhum alerta ativo no cenário atual.
                  </div>
                )}
              </div>
              <div className="mt-4 flex items-start gap-2 border-t pt-3 text-[9px] leading-4 text-muted-foreground">
                <ShieldCheck className="mt-0.5 h-3.5 w-3.5 shrink-0 text-primary" />
                Gerado deterministicamente pelo motor — sem dependência de LLM.
              </div>
            </section>
          </div>
          <SimulationHistory items={project.simulationHistory ?? []} targetDays={project.targetDays} currentStateVersion={project.stateVersion} />
        </>
      )}
      <section className="overflow-hidden rounded-xl border bg-card">
        <div className="flex flex-col gap-4 border-b p-5 lg:flex-row lg:items-center lg:justify-between">
          <div>
            <h2 className="text-sm font-semibold">Tabela crítica de tarefas</h2>
            <p className="mt-1 text-[11px] text-muted-foreground">
              WBS híbrida · estimativas PERT e índice de criticidade do Monte Carlo
            </p>
          </div>
          <div className="flex w-full min-w-0 flex-wrap items-center gap-2 lg:w-auto">
            <Select
              value={statusFilter}
              onValueChange={(value) =>
                navigate({
                  to: ".",
                  search: (previous) => ({
                    ...previous,
                    status: value as TaskStatusFilter,
                    page: 1,
                  }),
                })
              }
            >
              <SelectTrigger
                size="sm"
                className="w-full sm:w-[155px]"
                aria-label="Filtrar tarefas por status"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="ALL">Todos os status</SelectItem>
                <SelectItem value="TODO">{taskStatusLabels.TODO}</SelectItem>
                <SelectItem value="IN_PROGRESS">{taskStatusLabels.IN_PROGRESS}</SelectItem>
                <SelectItem value="IN_REVIEW">{taskStatusLabels.IN_REVIEW}</SelectItem>
                <SelectItem value="DONE">{taskStatusLabels.DONE}</SelectItem>
                <SelectItem value="CANCELLED">{taskStatusLabels.CANCELLED}</SelectItem>
              </SelectContent>
            </Select>
            <Select
              value={sortBy}
              onValueChange={(value) =>
                navigate({
                  to: ".",
                  search: (previous) => ({ ...previous, sort: value as TaskSortField, page: 1 }),
                })
              }
            >
              <SelectTrigger size="sm" className="min-w-0 flex-1 sm:w-[175px] sm:flex-none" aria-label="Ordenar tarefas por">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="issue">Número da issue</SelectItem>
                <SelectItem value="progress">Progresso (c_i)</SelectItem>
                <SelectItem value="criticality">Criticidade (IC_i)</SelectItem>
                <SelectItem value="status">Status</SelectItem>
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="icon-sm"
              onClick={() =>
                navigate({
                  to: ".",
                  search: (previous) => ({
                    ...previous,
                    dir: sortDir === "asc" ? "desc" : "asc",
                    page: 1,
                  }),
                })
              }
              aria-label={
                sortDir === "asc"
                  ? "Ordem crescente — alternar para decrescente"
                  : "Ordem decrescente — alternar para crescente"
              }
              title={
                sortDir === "asc"
                  ? "Ordem crescente (clique para inverter)"
                  : "Ordem decrescente (clique para inverter)"
              }
            >
              {sortDir === "asc" ? (
                <ArrowUp className="h-3.5 w-3.5" />
              ) : (
                <ArrowDown className="h-3.5 w-3.5" />
              )}
            </Button>
            <NewDependencyDialog projectId={project.id} tasks={tasks} />
            <NewTaskDialog projectId={project.id} nextKey={101 + tasks.length} />
          </div>
        </div>
        <div className="divide-y md:hidden" aria-label="Lista móvel de tarefas">
          {visibleTasks.length === 0 ? (
            <div className="px-4 py-10 text-center text-xs text-muted-foreground">
              <EmptyTasksState
                statusFilter={statusFilter}
                onClearFilter={() =>
                  navigate({
                    to: ".",
                    search: (previous) => ({ ...previous, status: "ALL", page: 1 }),
                  })
                }
              />
            </div>
          ) : (
            visibleTasks.map((task) => {
              const activeRisks = task.risks.filter((risk) => risk.status === "ACTIVE");
              return (
                <article key={task.id} className="min-w-0 space-y-3 p-4 text-xs">
                  <div className="flex min-w-0 items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <span className="font-mono text-[10px] text-primary">{task.externalKey}</span>
                      <div className="mt-0.5 break-words font-medium leading-snug">{task.titleSanitized}</div>
                    </div>
                    <TaskStatusBadge status={task.status} />
                  </div>
                  <div className="grid grid-cols-2 gap-3 rounded-lg bg-secondary/35 p-3">
                    <div className="min-w-0">
                      <div className="mb-1 text-[9px] uppercase tracking-wider text-muted-foreground">Progresso</div>
                      <ProgressBar value={task.progress} />
                    </div>
                    <div className="min-w-0">
                      <div className="mb-1 text-[9px] uppercase tracking-wider text-muted-foreground">Criticidade</div>
                      <ProgressBar
                        value={task.criticalityIndex}
                        tone={
                          task.criticalityIndex >= 75
                            ? "critical"
                            : task.criticalityIndex >= 40
                              ? "warning"
                              : "primary"
                        }
                        label={`IC de ${task.titleSanitized}`}
                      />
                    </div>
                    <div className="min-w-0">
                      <div className="text-[9px] uppercase tracking-wider text-muted-foreground">PERT (d.u.)</div>
                      <div className="mt-0.5 font-mono text-[11px]">
                        {formatNumber(task.optimistic, 1)} / <strong>{formatNumber(task.mostLikely, 1)}</strong> / {formatNumber(task.pessimistic, 1)}
                      </div>
                    </div>
                    <div className="min-w-0">
                      <div className="text-[9px] uppercase tracking-wider text-muted-foreground">Folga TF_i</div>
                      <div className="mt-0.5 font-mono text-[11px]">{formatNumber(task.totalFloat)} d.u.</div>
                    </div>
                  </div>
                  {activeRisks.length > 0 && (
                    <div className="space-y-1.5">
                      {activeRisks.map((risk) => (
                        <div key={risk.id} className="rounded-md border border-warning/20 bg-warning-soft px-2.5 py-1.5 text-[10px]">
                          <span className="font-mono font-semibold text-warning">{risk.id}</span>{" "}
                          <span className="break-words">{risk.title}</span>
                        </div>
                      ))}
                    </div>
                  )}
                  <div className="flex justify-end">
                    <NewTaskDialog projectId={project.id} nextKey={101 + tasks.length} task={task} />
                  </div>
                </article>
              );
            })
          )}
        </div>
        <div className="scrollbar-subtle hidden overflow-x-auto md:block">
          <table className="w-full min-w-[1120px] border-collapse text-left">
            <thead className="bg-secondary/45 text-[9px] uppercase tracking-[0.09em] text-muted-foreground">
              <tr>
                <th className="px-4 py-3 font-medium">Tarefa</th>
                <th className="px-3 py-3 font-medium">Status</th>
                <th className="px-3 py-3 font-medium">Progresso c_i</th>
                <th className="px-3 py-3 font-medium">PERT t_o / t_m / t_p</th>
                <th className="px-3 py-3 font-medium">Folga TF_i</th>
                <th className="px-3 py-3 font-medium">Índice de criticidade</th>
                <th className="px-4 py-3 font-medium">Riscos ativos</th>
                <th className="px-3 py-3 font-medium">Ações</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {visibleTasks.length === 0 ? (
                <tr>
                  <td colSpan={8} className="px-4 py-10 text-center text-xs text-muted-foreground">
                    <EmptyTasksState
                      statusFilter={statusFilter}
                      onClearFilter={() =>
                        navigate({
                          to: ".",
                          search: (previous) => ({ ...previous, status: "ALL", page: 1 }),
                        })
                      }
                    />
                  </td>
                </tr>
              ) : (
                visibleTasks.map((task) => (
                  <tr key={task.id} className="text-xs transition-colors hover:bg-secondary/25">
                    <td className="max-w-64 px-4 py-4">
                      <div className="flex items-center gap-3">
                        <span className="font-mono text-[10px] text-primary">
                          {task.externalKey}
                        </span>
                        <div className="min-w-0">
                          <div className="truncate font-medium" title={task.titleSanitized}>
                            {task.titleSanitized}
                          </div>
                          <div className="mt-1 font-mono text-[9px] text-muted-foreground">
                            {task.id.replace("task-", "").toUpperCase()}
                          </div>
                        </div>
                      </div>
                    </td>
                    <td className="px-3 py-4">
                      <TaskStatusBadge status={task.status} />
                    </td>
                    <td className="px-3 py-4">
                      <ProgressBar value={task.progress} />
                    </td>
                    <td className="px-3 py-4">
                      <span className="rounded bg-secondary px-2 py-1 font-mono text-[10px]">
                        {formatNumber(task.optimistic, 1)} /{" "}
                        <strong>{formatNumber(task.mostLikely, 1)}</strong> /{" "}
                        {formatNumber(task.pessimistic, 1)}
                      </span>
                    </td>
                    <td className="px-3 py-4 font-mono text-[11px]">
                      {formatNumber(task.totalFloat)}{" "}
                      <span className="text-[9px] text-muted-foreground">d.u.</span>
                    </td>
                    <td className="px-3 py-4">
                      <ProgressBar
                        value={task.criticalityIndex}
                        tone={
                          task.criticalityIndex >= 75
                            ? "critical"
                            : task.criticalityIndex >= 40
                              ? "warning"
                              : "primary"
                        }
                        label={`IC de ${task.titleSanitized}`}
                      />
                    </td>
                    <td className="px-4 py-4">
                      {task.risks.filter((risk) => risk.status === "ACTIVE").length ? (
                        task.risks
                          .filter((risk) => risk.status === "ACTIVE")
                          .map((risk) => (
                            <div
                              key={risk.id}
                              className="rounded-md border border-warning/20 bg-warning-soft px-2 py-1.5"
                            >
                              <span className="font-mono text-[9px] font-semibold text-warning">
                                {risk.id}
                              </span>
                              <span className="ml-1.5 text-[10px]">{risk.title}</span>
                              <div className="mt-1 font-mono text-[8px] text-muted-foreground">
                                p={formatNumber(risk.probability)} · Δ={formatNumber(risk.impact)}{" "}
                                d.u.
                              </div>
                            </div>
                          ))
                      ) : (
                        <span className="text-[10px] text-muted-foreground">Nenhum</span>
                      )}
                    </td>
                    <td className="px-3 py-4">
                      <NewTaskDialog
                        projectId={project.id}
                        nextKey={101 + tasks.length}
                        task={task}
                      />
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
        <div className="flex flex-col gap-3 border-t px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
            <span>Linhas por página</span>
            <Select
              value={String(limit)}
              onValueChange={(value) =>
                navigate({
                  to: ".",
                  search: (previous) => ({ ...previous, limit: Number(value), page: 1 }),
                })
              }
            >
              <SelectTrigger size="sm" className="w-16">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="5">5</SelectItem>
                <SelectItem value="10">10</SelectItem>
                <SelectItem value="20">20</SelectItem>
              </SelectContent>
            </Select>
            <span className="ml-2 font-mono text-[10px]">
              {sortedTasks.length ? (safePage - 1) * limit + 1 : 0}–
              {Math.min(safePage * limit, sortedTasks.length)} de {sortedTasks.length}
            </span>
          </div>
          <div className="flex items-center gap-1">
            <Button
              variant="outline"
              size="icon-sm"
              disabled={safePage <= 1}
              onClick={() =>
                navigate({ to: ".", search: (previous) => ({ ...previous, page: safePage - 1 }) })
              }
              aria-label="Página anterior"
            >
              <ChevronLeft />
            </Button>
            <span className="px-3 font-mono text-[10px] text-muted-foreground">
              {safePage} / {pageCount}
            </span>
            <Button
              variant="outline"
              size="icon-sm"
              disabled={safePage >= pageCount}
              onClick={() =>
                navigate({ to: ".", search: (previous) => ({ ...previous, page: safePage + 1 }) })
              }
              aria-label="Próxima página"
            >
              <ChevronRight />
            </Button>
          </div>
        </div>
      </section>
    </>
  );
}
