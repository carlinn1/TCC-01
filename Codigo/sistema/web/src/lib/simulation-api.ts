import { ApiError, apiRequest } from "@/lib/api-client";
import type { Scenario, SimulationHistoryItem, SimulationJobStatus } from "@/lib/demo-types";

export interface ApiSimulationAlert {
  type: "P85_EXCEEDS_TARGET" | "HIGH_CRITICALITY_INDEX";
  severity: "critical" | "warning";
  message: string;
  task_id?: string | undefined;
}

export interface ApiSimulationResp {
  job_id?: string | undefined;
  status?: SimulationJobStatus | undefined;
  base_state_version?: number | undefined;
  seed?: number | undefined;
  iterations?: number | undefined;
  correlation_rho?: number | undefined;
  t_cpm: number;
  mean_f: number;
  mcse_mean: number;
  p50: number;
  p85: number;
  p95: number;
  prob_target?: number | undefined;
  is_stale?: boolean | undefined;
  crit_indices?: Record<string, number> | undefined;
  distribution?: number[] | undefined;
  alerts?: ApiSimulationAlert[] | undefined;
}

export interface ApiSimulationJobResp {
  job_id: string;
  status: SimulationJobStatus;
  base_state_version: number;
  seed: number;
  iterations: number;
  correlation_rho: number;
  error_message?: string | undefined;
  scenario?: ApiSimulationResp | undefined;
}

export interface ApiSimulationHistoryRow {
  id: string;
  job_id?: string | undefined;
  base_state_version?: number | undefined;
  seed?: number | undefined;
  iterations?: number | undefined;
  target_days: number;
  t_cpm: number;
  mean_f?: number | undefined;
  mcse_mean?: number | undefined;
  p50: number;
  p85: number;
  p95: number;
  prob_target?: number | undefined;
  correlation_rho?: number | undefined;
  distribution?: number[] | undefined;
  is_stale?: boolean | undefined;
  created_at: string;
}

/**
 * Converte a resposta de simulação (síncrona ou via job concluído) em `Scenario` sem inventar bins.
 */
export function mapApiSimulationToScenario(sim: ApiSimulationResp, fallbackStateVersion: number): Scenario {
  return {
    tCpm: sim.t_cpm,
    meanF: sim.mean_f,
    mcseMean: sim.mcse_mean,
    p50: sim.p50,
    p85: sim.p85,
    p95: sim.p95,
    probTarget: sim.prob_target,
    iterations: sim.iterations,
    seed: sim.seed,
    correlationRho: sim.correlation_rho,
    isStale: Boolean(sim.is_stale),
    simulatedStateVersion: sim.base_state_version ?? fallbackStateVersion,
    simulatedAt: new Date().toISOString(),
    distribution: Array.isArray(sim.distribution) ? sim.distribution : [],
    alerts: (sim.alerts ?? []).map((a, idx) => ({
      id: `al-real-${idx}`,
      type: a.type,
      severity: a.severity,
      title: a.type === "P85_EXCEEDS_TARGET" ? "P85 excede a meta contratual" : "Índice de criticidade elevado",
      description: a.message,
      ...(a.task_id ? { taskId: a.task_id } : {}),
    })),
  };
}

/**
 * Converte o histórico persistido do PG16 (`GET /simulations/history`) para o modelo da UI.
 */
export function mapApiHistoryToItems(rows: ApiSimulationHistoryRow[]): SimulationHistoryItem[] {
  return rows.map((r) => ({
    id: r.id,
    jobId: r.job_id,
    baseStateVersion: r.base_state_version ?? 1,
    seed: r.seed ?? 420042,
    iterations: r.iterations ?? 10000,
    targetDays: r.target_days,
    tCpm: r.t_cpm,
    meanF: r.mean_f ?? r.p50,
    mcseMean: r.mcse_mean ?? 0,
    p50: r.p50,
    p85: r.p85,
    p95: r.p95,
    probTarget: r.prob_target ?? 0,
    correlationRho: r.correlation_rho ?? 0,
    distribution: Array.isArray(r.distribution) ? r.distribution : [],
    isStale: Boolean(r.is_stale),
    createdAt: r.created_at,
  }));
}

/**
 * Seleciona o registro mais recente do histórico priorizando `baseStateVersion` e depois `Date.parse(createdAt)`.
 */
export function selectLatestHistoryItem(items: SimulationHistoryItem[]): SimulationHistoryItem | undefined {
  if (items.length === 0) return undefined;
  return [...items].sort((a, b) => {
    if (b.baseStateVersion !== a.baseStateVersion) return b.baseStateVersion - a.baseStateVersion;
    return (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0);
  })[0];
}

/**
 * Constrói um `Scenario` a partir do registro mais recente do histórico após recarregamento (F5).
 */
export function historyItemToScenario(item: SimulationHistoryItem, currentVersion: number): Scenario {
  return {
    tCpm: item.tCpm,
    meanF: item.meanF,
    mcseMean: item.mcseMean,
    p50: item.p50,
    p85: item.p85,
    p95: item.p95,
    probTarget: item.probTarget,
    iterations: item.iterations,
    seed: item.seed,
    correlationRho: item.correlationRho,
    isStale: item.isStale || item.baseStateVersion < currentVersion,
    simulatedStateVersion: item.baseStateVersion,
    simulatedAt: item.createdAt,
    distribution: item.distribution,
    alerts: [],
  };
}

interface PollOptions {
  signal?: AbortSignal | undefined;
  timeoutMs?: number | undefined;
  initialDelayMs?: number | undefined;
  maxDelayMs?: number | undefined;
}

function waitPollTick(delayMs: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException("Polling cancelado", "AbortError"));
      return;
    }
    const finish = () => {
      cleanup();
      resolve();
    };
    const onAbort = () => {
      cleanup();
      reject(new DOMException("Polling cancelado", "AbortError"));
    };
    const onVisibility = () => {
      if (typeof document !== "undefined" && !document.hidden) finish();
    };
    const timer = window.setTimeout(finish, delayMs);
    const cleanup = () => {
      window.clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
      if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onVisibility);
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    if (typeof document !== "undefined") document.addEventListener("visibilitychange", onVisibility);
  });
}

const POLL_BACKOFF_FACTOR = 1.35;

/**
 * Faz polling de `GET /simulations/jobs/{jobID}` com backoff suave, Page Visibility API e cancelamento seguro.
 */
export async function pollSimulationJob(
  projectId: string,
  jobId: string,
  opts: PollOptions = {},
): Promise<ApiSimulationJobResp> {
  const timeoutMs = opts.timeoutMs ?? 120_000;
  const maxDelay = opts.maxDelayMs ?? 2000;
  let delay = opts.initialDelayMs ?? 750;
  let activeElapsed = 0;

  while (activeElapsed < timeoutMs) {
    if (opts.signal?.aborted) throw new DOMException("Polling cancelado", "AbortError");
    if (typeof document !== "undefined" && document.hidden) {
      await waitPollTick(delay, opts.signal);
      continue;
    }
    const started = Date.now();
    const job = await apiRequest<ApiSimulationJobResp>(
      `/api/v1/projects/${projectId}/simulations/jobs/${jobId}`,
      opts.signal ? { signal: opts.signal } : {},
    );
    if (job.status === "COMPLETED") return job;
    if (job.status === "FAILED") {
      throw new ApiError(500, job.error_message || "O sim-worker não conseguiu concluir a simulação.");
    }
    activeElapsed += Date.now() - started;
    await waitPollTick(delay, opts.signal);
    activeElapsed += delay;
    delay = Math.min(Math.round(delay * POLL_BACKOFF_FACTOR), maxDelay);
  }
  throw new ApiError(504, "A simulação excedeu o tempo de espera no worker. Recarregue a página para acompanhar.");
}
