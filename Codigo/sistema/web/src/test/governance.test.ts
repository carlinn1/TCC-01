import { describe, expect, it } from "vitest";
import { createEmptyState, mapApiProjectToProject } from "@/lib/demo-store";
import { createInitialDemoState } from "@/lib/demo-data";
import { approvalBlockReason, can, isDraftExpired, requiresDoubleConfirmation, validatePert, wouldCreateCycle } from "@/lib/governance";

const state = createInitialDemoState();
const riskProposal = state.proposals.find((proposal) => proposal.id === "prop-risk-r1")!;
const shiftProposal = state.proposals.find((proposal) => proposal.id === "prop-shift-t2")!;
const baselineProposal = state.proposals.find((proposal) => proposal.id === "prop-baseline")!;

describe("RBAC da especificação", () => {
  it("permite ao MANAGER criar projetos e governar dependências e propostas", () => {
    expect(can("MANAGER", "CREATE_PROJECT")).toBe(true);
    expect(can("MANAGER", "MANAGE_DEPENDENCIES")).toBe(true);
    expect(can("MANAGER", "APPROVE_PROPOSALS")).toBe(true);
    expect(can("MANAGER", "PROMOTE_RISKS")).toBe(true);
  });
  it("permite ao DEVELOPER editar tarefas, mas não aprovar ou alterar DAG", () => {
    expect(can("DEVELOPER", "EDIT_TASKS")).toBe(true);
    expect(can("DEVELOPER", "APPROVE_PROPOSALS")).toBe(false);
    expect(can("DEVELOPER", "MANAGE_DEPENDENCIES")).toBe(false);
    expect(can("DEVELOPER", "CREATE_PROJECT")).toBe(false);
  });
  it("mantém AUDITOR somente leitura", () => {
    expect(can("AUDITOR", "EDIT_TASKS")).toBe(false);
    expect(can("AUDITOR", "PROMOTE_RISKS")).toBe(false);
    expect(can("AUDITOR", "APPROVE_PROPOSALS")).toBe(false);
  });
});
describe("Governança fail-closed", () => {
  it("exige dupla confirmação para a mudança de +45% sem evento empírico", () => {
    expect(requiresDoubleConfirmation(shiftProposal, 12.77)).toBe(true);
    expect(approvalBlockReason(shiftProposal, 42, 12.77, "MANAGER", false, "Justificativa empírica validada")).toContain("dupla confirmação");
  });
  it("exige justificativa quando a dupla confirmação é obrigatória", () => {
    expect(approvalBlockReason(shiftProposal, 42, 12.77, "MANAGER", true, "")).toContain("justificativa");
    expect(approvalBlockReason(shiftProposal, 42, 12.77, "MANAGER", true, "Revisão técnica realizada com responsável")).toBeNull();
  });
  it("exige dupla confirmação em atualização da baseline e deriva maior que 20%", () => {
    expect(requiresDoubleConfirmation(baselineProposal, 12.77)).toBe(true);
    expect(requiresDoubleConfirmation({ ...riskProposal, impact: { ...riskProposal.impact, p85: 3 } }, 12.77)).toBe(true);
  });
  it("bloqueia aprovação quando a versão do projeto avançou", () => {
    expect(approvalBlockReason(riskProposal, 43, 12.77, "MANAGER", true, "Validado pelo gestor")).toContain("Estado do projeto avançou");
  });
  it("bloqueia a decisão por DEVELOPER e AUDITOR", () => {
    expect(approvalBlockReason(riskProposal, 42, 12.77, "DEVELOPER", true, "Validado pelo gestor")).toContain("MANAGER");
    expect(approvalBlockReason(riskProposal, 42, 12.77, "AUDITOR", true, "Validado pelo gestor")).toContain("MANAGER");
  });
  it("permite mitigação validada sem dupla confirmação adicional", () => {
    expect(approvalBlockReason(riskProposal, 42, 12.77, "MANAGER", false, "")).toBeNull();
  });
});
describe("DAG e PERT", () => {
  const dependencies = state.dependencies.filter((dependency) => dependency.projectId === "prj-diamond");
  it("rejeita T4 → T1 porque fecha um ciclo na rede diamante", () => {
    expect(wouldCreateCycle(dependencies, "task-t4", "task-t1")).toBe(true);
  });
  it("rejeita autorreferência e dependência duplicada", () => {
    expect(wouldCreateCycle(dependencies, "task-t1", "task-t1")).toBe(true);
    expect(wouldCreateCycle(dependencies, "task-t1", "task-t2")).toBe(true);
  });
  it("aceita relação acíclica entre os ramos", () => {
    expect(wouldCreateCycle(dependencies, "task-t2", "task-t3")).toBe(false);
  });
  it("valida valores positivos e a ordem das estimativas PERT", () => {
    expect(validatePert(0, 2, 4)).not.toBeNull();
    expect(validatePert(5, 2, 4)).not.toBeNull();
    expect(validatePert(2, 3, 5)).toBeNull();
  });
});

describe("Expiração de rascunhos", () => {
  it("expira após mais de 5 versões ou 7 dias", () => {
    expect(isDraftExpired(40, 45, "2026-12-30T00:00:00Z", Date.parse("2026-12-24T00:00:00Z"))).toBe(false);
    expect(isDraftExpired(40, 46, "2026-12-30T00:00:00Z", Date.parse("2026-12-24T00:00:00Z"))).toBe(true);
    expect(isDraftExpired(40, 42, "2026-12-23T00:00:00Z", Date.parse("2026-12-24T00:00:00Z"))).toBe(true);
  });
});

describe("Workspace real sem mocks (Onda M6)", () => {
  it("createEmptyState inicializa todas as coleções vazias", () => {
    const empty = createEmptyState();
    expect(empty.projects).toEqual([]);
    expect(empty.tasks).toEqual([]);
    expect(empty.events).toEqual([]);
    expect(empty.anchors).toEqual([]);
  });

  it("mapApiProjectToProject converte snake_case da API para camelCase com defaults seguros", () => {
    const mapped = mapApiProjectToProject({
      id: "p-real-1",
      name: "TCC-01",
      target_days: 20,
      state_version: 3,
      baseline_version: 2,
      c_rev: 0.85,
      lambda: 4,
    });
    expect(mapped.id).toBe("p-real-1");
    expect(mapped.code).toBe("TCC0");
    expect(mapped.targetDays).toBe(20);
    expect(mapped.stateVersion).toBe(3);
    expect(mapped.baselineVersion).toBe(2);
    expect(mapped.cRev.toFixed(2)).toBe("0.85");
    expect(mapped.scenario).toBeNull();
  });
});
