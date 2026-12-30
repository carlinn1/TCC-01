import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DistributionChart } from "@/components/distribution-chart";
import { SimulationHistory } from "@/components/simulation-history";
import { historyItemToScenario, mapApiHistoryToItems, selectLatestHistoryItem } from "@/lib/simulation-api";

describe("Simulation UI (Issue #6 — cópula, P(F<=meta) e histórico real)", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllEnvs();
  });

  it("renderiza DistributionChart com distribution vazia e com bins reais sem NaN", () => {
    const emptyScenario = {
      tCpm: 10,
      meanF: 11.2,
      mcseMean: 0.02,
      p50: 11,
      p85: 12.5,
      p95: 13.4,
      probTarget: 0.62,
      iterations: 10000,
      seed: 420042,
      correlationRho: 0.35,
      isStale: false,
      simulatedStateVersion: 2,
      simulatedAt: "2026-12-30T12:00:00Z",
      distribution: [],
      alerts: [],
    };
    const { container, rerender } = render(<DistributionChart scenario={emptyScenario} targetDays={12} />);
    expect(screen.getByText(/Histograma indisponível/i)).toBeTruthy();
    expect(screen.getByText(/10\.000 iterações · semente 420042 · ρ = 0,35/)).toBeTruthy();
    expect(container.innerHTML).not.toContain("NaN");
    expect(container.innerHTML).not.toContain("100.000");

    rerender(<DistributionChart scenario={{ ...emptyScenario, distribution: [2, 8, 25, 40, 15, 6, 3, 1] }} targetDays={12} />);
    expect(container.querySelectorAll("rect").length).toBeGreaterThanOrEqual(8);
    expect(container.querySelector("[style]")).toBeNull();
  });

  it("renderiza SimulationHistory ordenado DESC com Stale por baseStateVersion e sem style inline", () => {
    const items = mapApiHistoryToItems([
      {
        id: "h-old",
        base_state_version: 1,
        seed: 420042,
        iterations: 10000,
        target_days: 12,
        t_cpm: 9,
        p50: 10,
        p85: 11.5,
        p95: 12.8,
        prob_target: 0.85,
        correlation_rho: 0,
        is_stale: false,
        created_at: "2026-12-29T10:00:00Z",
      },
      {
        id: "h-new",
        base_state_version: 2,
        seed: 420042,
        iterations: 10000,
        target_days: 12,
        t_cpm: 9.5,
        p50: 10.5,
        p85: 12.4,
        p95: 13.6,
        prob_target: 0.642,
        correlation_rho: 0.3,
        is_stale: false,
        created_at: "2026-12-30T10:00:00.123Z",
      },
    ]);
    const { container } = render(<SimulationHistory items={items} targetDays={12} currentStateVersion={2} />);
    expect(screen.getAllByText(/64,2%/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/v2/).length).toBeGreaterThan(0);
    expect(screen.getAllByText("Stale").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Atual").length).toBeGreaterThan(0);
    expect(container.querySelector("[style]")).toBeNull();

    expect(selectLatestHistoryItem(items)?.id).toBe("h-new");
    const hydrated = historyItemToScenario(items[1]!, 3);
    expect(hydrated.isStale).toBe(true);
    expect(hydrated.probTarget).toBe(0.642);
  });

  it("acompanha QUEUED → RUNNING → COMPLETED e cancela pollSimulationJob via AbortController", async () => {
    vi.stubEnv("VITE_API_BASE_URL", "http://localhost:8080");
    vi.resetModules();
    const simApi = await import("@/lib/simulation-api");
    const fetchSpy = vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(new Response(JSON.stringify({ job_id: "j1", status: "QUEUED", base_state_version: 2, seed: 420042, iterations: 10000, correlation_rho: 0 }), { status: 200, headers: { "Content-Type": "application/json" } }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ job_id: "j1", status: "RUNNING", base_state_version: 2, seed: 420042, iterations: 10000, correlation_rho: 0 }), { status: 200, headers: { "Content-Type": "application/json" } }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ job_id: "j1", status: "COMPLETED", base_state_version: 2, seed: 420042, iterations: 10000, correlation_rho: 0, scenario: { t_cpm: 10, mean_f: 11, mcse_mean: 0.01, p50: 11, p85: 12, p95: 13, prob_target: 0.8 } }), { status: 200, headers: { "Content-Type": "application/json" } }));

    const done = await simApi.pollSimulationJob("p1", "j1", { initialDelayMs: 1, maxDelayMs: 2 });
    expect(done.status).toBe("COMPLETED");
    expect(done.scenario?.prob_target).toBe(0.8);
    expect(fetchSpy).toHaveBeenCalledTimes(3);

    const ctrl = new AbortController();
    ctrl.abort();
    await expect(simApi.pollSimulationJob("p1", "j1", { signal: ctrl.signal })).rejects.toThrow(/cancelado/i);
  });
});
