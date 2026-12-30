import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ProposalCard } from "@/components/proposal-card";
import { createGovernanceEntities } from "@/lib/demo-data-governance";
import type { Project, Proposal } from "@/lib/demo-types";
import { mapApiDraftToDraftRisk, mapApiProposalToProposal } from "@/lib/governance-api";

vi.mock("@/lib/demo-store", () => ({
  useDemo: () => ({
    approveProposal: vi.fn(),
    rejectProposal: vi.fn(),
    loadProjectDetails: vi.fn(),
    refreshProjects: vi.fn(),
  }),
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}));

describe("Governança API & Mappers (Issue #5 — zero dual-schema)", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllEnvs();
  });

  it("mapeia delta_mean_f real (0 quando ausente, nunca delta_p50) e DeltaCritIndices", () => {
    const base = {
      id: "prop-1",
      project_id: "prj-1",
      action_type: "UPDATE_TASK_ESTIMATES" as const,
      category: 2,
      base_state_version: 3,
      summary: "Ajustar T2",
      warning: "UNVERIFIED_ESTIMATE_SHIFT_WARNING",
      empirical_event: false,
      requires_double_confirm: true,
      raw_rationale_unverified: "<script>alert(1)</script>",
      diff: [{ target: "#2", parameter: "t_o / t_m / t_p", before: "1/2/3", after: "2/4/6" }],
      delta_p50: 0.95,
      delta_p85: 2.1,
      delta_p95: 2.8,
      delta_crit_indices: { t2: 0.125, t1: 0 },
      status: "PENDING_APPROVAL" as const,
      created_at: "2026-12-30T10:00:00Z",
    };
    const withMean = mapApiProposalToProposal({ ...base, delta_mean_f: 1.42 }, "prj-1");
    expect(withMean.impact.mean).toBe(1.42);
    expect(withMean.impact.p85).toBe(2.1);
    expect(withMean.warning).toBe("UNVERIFIED_ESTIMATE_SHIFT_WARNING");
    expect(withMean.requiresDoubleConfirm).toBe(true);
    expect(withMean.impact.criticality).toEqual([{ taskId: "t2", delta: 0.125 }]);

    const withoutMean = mapApiProposalToProposal(base, "prj-1");
    expect(withoutMean.impact.mean).toBe(0);
  });

  it("preserva exclusivamente os status canônicos do PostgreSQL 16 em draft_risks", () => {
    for (const status of ["DRAFT", "PROMOTED", "EXPIRED", "REJECTED"] as const) {
      const d = mapApiDraftToDraftRisk({
        id: `d-${status}`,
        project_id: "prj-1",
        title: "Risco",
        probability: 0.3,
        impact_days: 1.5,
        base_state_version: 2,
        status,
        created_at: "2026-12-30T10:00:00Z",
        expires_at: "2027-01-06T10:00:00Z",
      }, "prj-1");
      expect(d.status).toBe(status);
    }
  });

  it("mantém deltas de criticidade de demo-data-governance na escala canônica [-1, 1]", () => {
    const gov = createGovernanceEntities();
    for (const p of gov.proposals) {
      for (const c of p.impact.criticality) {
        expect(Math.abs(c.delta)).toBeLessThanOrEqual(1);
      }
    }
  });

  it("propaga erro 409 STALE / 422 via fetch real sem fallback silencioso", async () => {
    vi.stubEnv("VITE_API_BASE_URL", "http://localhost:8080");
    vi.resetModules();
    const api = await import("@/lib/governance-api");
    const fetchMock = vi.spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ message: "proposta marcada como STALE" }), {
          status: 409,
          headers: { "Content-Type": "application/json" },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ message: "Execute uma simulação baseline" }), {
          status: 422,
          headers: { "Content-Type": "application/json" },
        }),
      );

    await expect(
      api.decideProposalRequest({ projectId: "p1", proposalId: "pr1", decision: "APPROVED" }),
    ).rejects.toThrow("STALE");
    await expect(
      api.decideDraftRiskRequest({ projectId: "p1", draftId: "d1", decision: "PROMOTED" }),
    ).rejects.toThrow("baseline");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("renderiza ProposalCard com Δ IC_i em p.p., rationale sem XSS e ergonomia mobile", () => {
    const project: Project = {
      id: "prj-1",
      code: "PRJ",
      name: "Projeto",
      description: "",
      targetDays: 12,
      stateVersion: 3,
      baselineVersion: 1,
      cRev: 1,
      lambda: 0.5,
      repository: "unb/tcc",
      lastSyncAt: "2026-12-30T10:00:00Z",
      syncStatus: "SYNCED",
      userRole: "MANAGER",
      scenario: {
        tCpm: 8,
        meanF: 9,
        mcseMean: 0.05,
        p50: 9,
        p85: 10.5,
        p95: 11.2,
        isStale: false,
        simulatedStateVersion: 3,
        simulatedAt: "2026-12-30T10:00:00Z",
        distribution: [],
        alerts: [],
      },
    };
    const proposal: Proposal = {
      id: "prop-ui",
      projectId: "prj-1",
      actionType: "UPDATE_TASK_ESTIMATES",
      trigger: "Assistente IA",
      status: "PENDING_APPROVAL",
      baseStateVersion: 3,
      createdAt: "2026-12-30T10:00:00Z",
      summary: "Revisar T2",
      warning: "UNVERIFIED_ESTIMATE_SHIFT_WARNING",
      empiricalEvent: false,
      requiresDoubleConfirm: true,
      diff: [{ target: "#2", parameter: "t_m", before: "5", after: "8" }],
      impact: {
        p50: 0.5,
        p85: 1.2,
        p95: 1.8,
        mean: 0.7,
        criticality: [{ taskId: "t2", delta: -0.081 }],
      },
      rationale: "<script>alert(1)</script>",
    };

    const { container } = render(
      <ProposalCard proposal={proposal} project={project} tasks={[]} />,
    );
    expect(screen.getByText(/−8,10 p\.p\./)).toBeTruthy();
    expect(container.querySelector("script")).toBeNull();
    const textarea = screen.getByRole("textbox");
    expect(textarea.className).toContain("text-base");
    expect(textarea.className).toContain("sm:text-sm");
    const approveBtn = screen.getByRole("button", { name: /Aprovar alteração/i });
    expect(approveBtn.className).toContain("min-h-[44px]");
  });
});
