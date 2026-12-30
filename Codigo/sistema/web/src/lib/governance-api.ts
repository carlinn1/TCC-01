import { apiRequest } from "@/lib/api-client";
import type { DiffRow, DraftRisk, DraftRiskStatus, Proposal, ProposalStatus } from "@/lib/demo-types";

const MIN_CRITICALITY_DELTA = 0.0001;

export interface ApiProposal {
  id: string;
  project_id: string;
  action_type: Proposal["actionType"];
  category: number;
  base_state_version: number;
  summary: string;
  warning?: string | undefined;
  empirical_event?: boolean | undefined;
  requires_double_confirm?: boolean | undefined;
  raw_rationale_unverified: string;
  diff?: DiffRow[] | undefined;
  delta_mean_f?: number | undefined;
  delta_p50: number;
  delta_p85: number;
  delta_p95: number;
  delta_crit_indices?: Record<string, number> | undefined;
  status: ProposalStatus;
  created_at: string;
}

export interface ApiDraftRisk {
  id: string;
  project_id: string;
  task_id?: string | undefined;
  title: string;
  probability: number;
  impact_days: number;
  base_state_version: number;
  status: DraftRiskStatus;
  created_at: string;
  expires_at: string;
}

function mapCriticalityDeltas(raw?: Record<string, number>): Array<{ taskId: string; delta: number }> {
  return Object.entries(raw ?? {})
    .filter(([, delta]) => Number.isFinite(delta) && Math.abs(delta) > MIN_CRITICALITY_DELTA)
    .map(([taskId, delta]) => ({ taskId, delta }));
}

function resolveDiffRows(p: ApiProposal): DiffRow[] {
  if (p.diff && p.diff.length > 0) return p.diff;
  return [{ target: "Baseline", parameter: "Resumo IA", before: "Atual", after: p.summary }];
}

/**
 * Converte uma proposta retornada por `GET /api/v1/projects/{id}/proposals` para o modelo da UI.
 * Usa `delta_mean_f` real do motor CRN (sem fallback indevido para `delta_p50`).
 */
export function mapApiProposalToProposal(p: ApiProposal, fallbackProjectId: string): Proposal {
  return {
    id: p.id,
    projectId: p.project_id || fallbackProjectId,
    actionType: p.action_type,
    trigger: "Assistente IA",
    status: p.status,
    baseStateVersion: p.base_state_version,
    createdAt: p.created_at,
    summary: p.summary,
    warning: p.warning === "UNVERIFIED_ESTIMATE_SHIFT_WARNING" ? "UNVERIFIED_ESTIMATE_SHIFT_WARNING" : null,
    empiricalEvent: Boolean(p.empirical_event),
    requiresDoubleConfirm: Boolean(p.requires_double_confirm),
    diff: resolveDiffRows(p),
    impact: {
      p50: p.delta_p50,
      p85: p.delta_p85,
      p95: p.delta_p95,
      mean: p.delta_mean_f ?? 0,
      criticality: mapCriticalityDeltas(p.delta_crit_indices),
    },
    rationale: p.raw_rationale_unverified,
  };
}

/**
 * Converte um rascunho de risco do backend (`DRAFT | PROMOTED | EXPIRED | REJECTED`) sem dual-schema.
 */
export function mapApiDraftToDraftRisk(d: ApiDraftRisk, fallbackProjectId: string): DraftRisk {
  return {
    id: d.id,
    projectId: d.project_id || fallbackProjectId,
    title: d.title,
    descriptionPlain: d.title,
    suggestedProbability: d.probability,
    suggestedImpact: d.impact_days,
    status: d.status,
    createdStateVersion: d.base_state_version,
    createdAt: d.created_at,
    expiresAt: d.expires_at,
    source: "Assistente IA",
  };
}

/**
 * Envia a decisão humana (`APPROVED` ou `REJECTED`) para uma proposta Categoria 2 no Core PM.
 */
export async function decideProposalRequest(input: {
  projectId: string;
  proposalId: string;
  decision: "APPROVED" | "REJECTED";
  confirmed?: boolean;
  justification?: string;
}): Promise<{ proposal: ApiProposal }> {
  return apiRequest<{ proposal: ApiProposal }>(
    `/api/v1/projects/${input.projectId}/proposals/${input.proposalId}/decide`,
    {
      method: "POST",
      body: JSON.stringify({
        decision: input.decision,
        confirmed: input.confirmed ?? false,
        justification: input.justification ?? "",
      }),
    },
  );
}

/**
 * Envia a decisão humana (`PROMOTED` ou `REJECTED`) para um rascunho em quarentena no Core PM.
 */
export async function decideDraftRiskRequest(input: {
  projectId: string;
  draftId: string;
  decision: "PROMOTED" | "REJECTED";
}): Promise<{ draft_risk: ApiDraftRisk; proposal?: ApiProposal | undefined }> {
  return apiRequest<{ draft_risk: ApiDraftRisk; proposal?: ApiProposal | undefined }>(
    `/api/v1/projects/${input.projectId}/draft-risks/${input.draftId}/decide`,
    {
      method: "POST",
      body: JSON.stringify({ decision: input.decision }),
    },
  );
}
