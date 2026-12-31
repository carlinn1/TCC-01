export type Role = "MANAGER" | "DEVELOPER" | "AUDITOR";
export type TaskStatus = "TODO" | "IN_PROGRESS" | "IN_REVIEW" | "DONE" | "CANCELLED";
export type ProposalStatus = "PENDING_APPROVAL" | "APPROVED" | "REJECTED" | "STALE" | "EXPIRED";
export type ActionType =
  | "UPDATE_TASK_ESTIMATES"
  | "MODIFY_DEPENDENCY_GRAPH"
  | "ACTIVATE_OR_MITIGATE_RISK"
  | "UPDATE_PROJECT_BASELINE";

export interface Session {
  sub: string;
  name: string;
  email: string;
  role: Role;
  token: string;
  avatarDataUrl?: string | undefined;
  githubUsername?: string | undefined;
  githubConnected?: boolean | undefined;
}

export interface ScenarioAlert {
  id: string;
  type: "P85_EXCEEDS_TARGET" | "HIGH_CRITICALITY_INDEX";
  severity: "critical" | "warning";
  title: string;
  description: string;
  taskId?: string;
}

export type SimulationJobStatus = "QUEUED" | "RUNNING" | "COMPLETED" | "FAILED";

export interface SimulationHistoryItem {
  id: string;
  jobId?: string | undefined;
  baseStateVersion: number;
  seed: number;
  iterations: number;
  targetDays: number;
  tCpm: number;
  meanF: number;
  mcseMean: number;
  p50: number;
  p85: number;
  p95: number;
  probTarget: number;
  correlationRho: number;
  distribution: number[];
  isStale: boolean;
  createdAt: string;
}

export interface Scenario {
  tCpm: number;
  meanF: number;
  mcseMean: number;
  p50: number;
  p85: number;
  p95: number;
  probTarget?: number | undefined;
  iterations?: number | undefined;
  seed?: number | undefined;
  correlationRho?: number | undefined;
  isStale: boolean;
  simulatedStateVersion: number;
  simulatedAt: string;
  distribution: number[];
  alerts: ScenarioAlert[];
}

export interface Project {
  id: string;
  name: string;
  code: string;
  description: string;
  targetDays: number;
  cRev: number;
  lambda: number;
  stateVersion: number;
  baselineVersion: number;
  repository: string;
  lastSyncAt: string;
  syncStatus: "SYNCED" | "SYNCING" | "ERROR";
  scenario: Scenario | null;
  simulationHistory?: SimulationHistoryItem[] | undefined;
  ciAlerts?: CiFailureAlert[] | undefined;
  userRole?: Role | undefined;
  iconDataUrl?: string | undefined;
}

export interface CiFailureAlert {
  id: string;
  taskId?: string | undefined;
  workflowName: string;
  conclusion: string;
  prNumber?: number | undefined;
  htmlUrl?: string | undefined;
  observedAt: string;
}

export interface ActiveRisk {
  id: string;
  title: string;
  probability: number;
  impact: number;
  status: "ACTIVE" | "MITIGATED";
}

export interface Task {
  id: string;
  projectId: string;
  externalKey: string;
  titleSanitized: string;
  status: TaskStatus;
  progress: number;
  optimistic: number;
  mostLikely: number;
  pessimistic: number;
  totalFloat: number;
  criticalityIndex: number;
  risks: ActiveRisk[];
}

export interface Dependency {
  id: string;
  projectId: string;
  predecessorId: string;
  successorId: string;
  type: "FS";
}

export interface DiffRow {
  target: string;
  parameter: string;
  before: string;
  after: string;
}

export interface Proposal {
  id: string;
  projectId: string;
  actionType: ActionType;
  trigger: string;
  status: ProposalStatus;
  baseStateVersion: number;
  createdAt: string;
  summary: string;
  warning: "UNVERIFIED_ESTIMATE_SHIFT_WARNING" | null;
  empiricalEvent: boolean;
  requiresDoubleConfirm?: boolean | undefined;
  diff: DiffRow[];
  impact: {
    p50: number;
    p85: number;
    p95: number;
    mean: number;
    criticality: Array<{ taskId: string; delta: number }>;
  };
  rationale: string;
}

export type DraftRiskStatus = "DRAFT" | "PROMOTED" | "EXPIRED" | "REJECTED";

export interface DraftRisk {
  id: string;
  projectId: string;
  title: string;
  descriptionPlain: string;
  suggestedProbability: number;
  suggestedImpact: number;
  status: DraftRiskStatus;
  createdStateVersion: number;
  createdAt: string;
  expiresAt: string;
  source: string;
}

export type ProjectEventType =
  | "PR_READY_FOR_REVIEW"
  | "PR_MERGED"
  | "PR_ABANDONED"
  | "ISSUE_CANCELLED"
  | "ISSUE_UPDATED"
  | "PR_REVIEW_SUBMITTED"
  | "PUSH"
  | "MEMBER_UPDATED"
  | "CI_FAILURE"
  | "CI_SUCCESS"
  | "github.sync";

export interface ProjectEvent {
  id: string;
  projectId: string;
  taskId?: string | undefined;
  type: ProjectEventType;
  deliveryId: string;
  observedAt: string;
  payloadMeta: Record<string, string | number | boolean>;
}

export interface AuditLog {
  id: string;
  projectId: string;
  seq: number;
  createdAt: string;
  actorId: string;
  actionType: string;
  prevHash: string;
  hash: string;
  payloadCanonical: string;
}

export interface AuditAnchor {
  id: string;
  projectId: string;
  seq: number;
  anchoredAt: string;
  headHash: string;
  authScheme: "ED25519";
  externalUri: string;
  status: "VERIFIED";
}

export interface DemoState {
  projects: Project[];
  tasks: Task[];
  dependencies: Dependency[];
  proposals: Proposal[];
  draftRisks: DraftRisk[];
  events: ProjectEvent[];
  auditLogs: AuditLog[];
  anchors: AuditAnchor[];
}

export interface NewProjectInput {
  name: string;
  targetDays: number;
  cRev: number;
  lambda: number;
}

export interface NewTaskInput {
  projectId: string;
  externalKey: string;
  title: string;
  status: TaskStatus;
  progress: number;
  optimistic: number;
  mostLikely: number;
  pessimistic: number;
}
