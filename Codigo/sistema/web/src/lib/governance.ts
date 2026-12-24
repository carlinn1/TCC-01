import type { Dependency, Proposal, Role } from "@/lib/demo-types";

export type Permission =
  | "CREATE_PROJECT"
  | "EDIT_TASKS"
  | "MANAGE_DEPENDENCIES"
  | "APPROVE_PROPOSALS"
  | "PROMOTE_RISKS";

const permissions: Record<Permission, Role[]> = {
  CREATE_PROJECT: ["MANAGER"],
  EDIT_TASKS: ["MANAGER", "DEVELOPER"],
  MANAGE_DEPENDENCIES: ["MANAGER"],
  APPROVE_PROPOSALS: ["MANAGER"],
  PROMOTE_RISKS: ["MANAGER"],
};

export function can(role: Role | null, permission: Permission): boolean {
  return role !== null && permissions[permission].includes(role);
}

export function wouldCreateCycle(
  dependencies: Dependency[],
  predecessorId: string,
  successorId: string,
): boolean {
  if (predecessorId === successorId) return true;
  if (dependencies.some((dependency) =>
    dependency.predecessorId === predecessorId && dependency.successorId === successorId
  )) return true;

  const adjacency = new Map<string, string[]>();
  for (const dependency of dependencies) {
    const targets = adjacency.get(dependency.predecessorId) ?? [];
    targets.push(dependency.successorId);
    adjacency.set(dependency.predecessorId, targets);
  }

  const pending = [successorId];
  const visited = new Set<string>();
  while (pending.length > 0) {
    const current = pending.pop();
    if (!current || visited.has(current)) continue;
    if (current === predecessorId) return true;
    visited.add(current);
    pending.push(...(adjacency.get(current) ?? []));
  }
  return false;
}

export function requiresDoubleConfirmation(proposal: Proposal, currentP85: number): boolean {
  const cumulativeDrift = currentP85 > 0 ? Math.abs(proposal.impact.p85 / currentP85) : 0;
  return proposal.warning === "UNVERIFIED_ESTIMATE_SHIFT_WARNING"
    || proposal.actionType === "UPDATE_PROJECT_BASELINE"
    || cumulativeDrift > 0.2;
}

export function approvalBlockReason(
  proposal: Proposal,
  currentStateVersion: number,
  currentP85: number,
  role: Role,
  confirmed: boolean,
  justification: string,
): string | null {
  if (!can(role, "APPROVE_PROPOSALS")) return "Esta ação exige o papel MANAGER.";
  if (proposal.status !== "PENDING_APPROVAL") return "Esta proposta não está mais pendente.";
  if (proposal.baseStateVersion < currentStateVersion) {
    return "Estado do projeto avançou — reexecute a simulação what-if antes de aprovar.";
  }
  if (requiresDoubleConfirmation(proposal, currentP85)) {
    if (!confirmed) return "Marque a dupla confirmação para continuar.";
    if (justification.trim().length < 10) return "Informe uma justificativa com pelo menos 10 caracteres.";
  }
  return null;
}

export function validatePert(optimistic: number, mostLikely: number, pessimistic: number): string | null {
  if ([optimistic, mostLikely, pessimistic].some((value) => !Number.isFinite(value) || value <= 0)) {
    return "As estimativas PERT devem ser números maiores que zero.";
  }
  if (optimistic > mostLikely || mostLikely > pessimistic) {
    return "Respeite a ordem: otimista ≤ mais provável ≤ pessimista.";
  }
  return null;
}

export function isDraftExpired(createdStateVersion: number, currentStateVersion: number, expiresAt: string, now = Date.now()): boolean {
  return currentStateVersion - createdStateVersion > 5 || new Date(expiresAt).getTime() <= now;
}
