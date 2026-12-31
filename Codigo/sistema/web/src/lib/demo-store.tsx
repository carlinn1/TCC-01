import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { createInitialDemoState } from "@/lib/demo-data";
import { ApiError, apiRequest, isMockMode } from "@/lib/api-client";
import {
  decideDraftRiskRequest,
  decideProposalRequest,
  mapApiDraftToDraftRisk,
  mapApiProposalToProposal,
  type ApiDraftRisk,
  type ApiProposal,
} from "@/lib/governance-api";
import {
  historyItemToScenario,
  mapApiHistoryToItems,
  mapApiSimulationToScenario,
  pollSimulationJob,
  selectLatestHistoryItem,
  type ApiSimulationHistoryRow,
  type ApiSimulationResp,
} from "@/lib/simulation-api";
import { approvalBlockReason, can, isDraftExpired, validatePert, wouldCreateCycle, type Permission } from "@/lib/governance";
import type {
  CiFailureAlert,
  DemoState,
  NewProjectInput,
  NewTaskInput,
  Project,
  ProjectEventType,
  Role,
  Scenario,
  Session,
} from "@/lib/demo-types";

type Theme = "light" | "dark";

export interface ApiProject {
  id: string;
  name: string;
  target_days: number;
  state_version: number;
  baseline_version: number;
  c_rev: number;
  lambda: number;
  role?: Role | undefined;
  repository?: string | undefined;
  icon_data_url?: string | undefined;
}

interface ApiTask {
  id: string;
  project_id: string;
  external_key: string;
  title_sanitized: string;
  t_o: number;
  t_m: number;
  t_p: number;
  progress_c: number;
  status: "TODO" | "IN_PROGRESS" | "IN_REVIEW" | "DONE" | "CANCELLED";
}

interface ApiDependency {
  pred_id: string;
  succ_id: string;
}

interface ApiProjectEvent {
  id: string;
  project_id: string;
  task_id?: string | null | undefined;
  delivery_id: string;
  event_type: ProjectEventType;
  payload_meta: string;
  observed_at: string;
}

interface ApiAuditLog {
  project_id: string;
  seq: number;
  timestamp: string;
  actor_id: string;
  action_type: string;
  payload_canonical: string;
  prev_hash: string;
  hash: string;
}

const MAX_TASK_TITLE_LEN = 120;
const DEMO_MEAN_FACTOR = 1.05;
const DEMO_P50_FACTOR = 1.04;
const DEMO_P85_FACTOR = 1.16;
const DEMO_P95_FACTOR = 1.25;

function parseSessionSafe(raw: string): Session | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return null;
    const candidate = parsed as Record<string, unknown>;
    if (typeof candidate["role"] !== "string" || !["MANAGER", "DEVELOPER", "AUDITOR"].includes(candidate["role"])) return null;
    return parsed as Session;
  } catch {
    return null;
  }
}

function parseDemoStateSafe(raw: string): DemoState | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return null;
    const candidate = parsed as Record<string, unknown>;
    if (!Array.isArray(candidate["projects"]) || !Array.isArray(candidate["tasks"])) return null;
    return parsed as DemoState;
  } catch {
    return null;
  }
}

function parseEventMetaSafe(raw: string): Record<string, string | number | boolean> {
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      return parsed as Record<string, string | number | boolean>;
    }
    return { raw };
  } catch {
    return { raw };
  }
}

function mapEventsToCIAlerts(events: ApiProjectEvent[]): CiFailureAlert[] {
  return events
    .filter((e) => e.event_type === "CI_FAILURE")
    .map((e) => {
      const meta = parseEventMetaSafe(e.payload_meta);
      const prRaw = meta["pr_number"];
      return {
        id: e.id,
        taskId: e.task_id ?? undefined,
        workflowName: typeof meta["workflow_name"] === "string" ? meta["workflow_name"] : "Workflow de CI",
        conclusion: typeof meta["conclusion"] === "string" ? meta["conclusion"] : "failure",
        prNumber: typeof prRaw === "number" && prRaw > 0 ? prRaw : undefined,
        htmlUrl: typeof meta["html_url"] === "string" ? meta["html_url"] : undefined,
        observedAt: e.observed_at,
      };
    });
}

function removeProjectFromState(current: DemoState, projectId: string): DemoState {
  return {
    ...current,
    projects: current.projects.filter((p) => p.id !== projectId),
    tasks: current.tasks.filter((t) => t.projectId !== projectId),
    dependencies: current.dependencies.filter((d) => d.projectId !== projectId),
    proposals: current.proposals.filter((p) => p.projectId !== projectId),
    draftRisks: current.draftRisks.filter((d) => d.projectId !== projectId),
    events: current.events.filter((e) => e.projectId !== projectId),
    auditLogs: current.auditLogs.filter((l) => l.projectId !== projectId),
  };
}

/**
 * Inicializa o estado vazio do workspace para o modo real conectado ao Core PM (PostgreSQL 16).
 */
export function createEmptyState(): DemoState {
  return {
    projects: [],
    tasks: [],
    dependencies: [],
    proposals: [],
    draftRisks: [],
    events: [],
    auditLogs: [],
    anchors: [],
  };
}

/**
 * Converte um projeto retornado pela API (`snake_case`) para o modelo local do workspace.
 */
export function mapApiProjectToProject(p: ApiProject): Project {
  const code = p.name
    .replace(/[^A-Za-z0-9]/g, "")
    .slice(0, 4)
    .toUpperCase() || "PRJ";
  return {
    id: p.id,
    code,
    name: p.name,
    description: p.repository ? `Repositório GitHub ${p.repository}` : "Projeto conectado ao Core PM (PostgreSQL 16).",
    repository: p.repository || "Não conectado",
    targetDays: Number.isFinite(p.target_days) ? p.target_days : 0,
    stateVersion: p.state_version ?? 1,
    baselineVersion: p.baseline_version ?? 1,
    cRev: Number.isFinite(p.c_rev) ? p.c_rev : 0.8,
    lambda: Number.isFinite(p.lambda) ? p.lambda : 4,
    lastSyncAt: new Date().toISOString(),
    syncStatus: "SYNCED",
    scenario: null,
    userRole: p.role,
    iconDataUrl: p.icon_data_url || undefined,
  };
}

interface DemoContextValue {
  state: DemoState;
  session: Session | null;
  hydrated: boolean;
  sessionNotice: string | null;
  theme: Theme;
  runningSimulationId: string | null;
  login: (email: string, password: string, role: Role) => Promise<void>;
  register: (name: string, email: string, password: string, role?: Role) => Promise<void>;
  startOAuth: (provider: "github" | "google", mode?: "login" | "connect") => Promise<void>;
  applyOAuthSession: (token: string, user: { id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean }) => void;
  applyGitHubConnectedUser: (user: { name: string; avatar_data_url?: string; github_username?: string; github_connected?: boolean }) => void;
  refreshProjects: () => Promise<void>;
  deleteProject: (projectId: string) => Promise<void>;
  leaveProject: (projectId: string) => Promise<void>;
  loadProjectDetails: (projectId: string) => Promise<void>;
  updateProfile: (input: { name: string; githubUsername?: string | undefined; avatarDataUrl?: string | undefined; currentPassword?: string | undefined; newPassword?: string | undefined }) => Promise<string>;
  syncGitHubName: () => Promise<string>;
  logout: () => void;
  toggleTheme: () => void;
  resetDemo: () => void;
  createProject: (input: NewProjectInput) => string;
  createTask: (input: NewTaskInput, taskId?: string) => void;
  addDependency: (projectId: string, predecessorId: string, successorId: string) => void;
  runSimulation: (projectId: string) => Promise<void>;
  approveProposal: (proposalId: string, confirmed: boolean, justification: string) => Promise<void>;
  rejectProposal: (proposalId: string) => Promise<void>;
  promoteDraft: (draftId: string) => Promise<void>;
  discardDraft: (draftId: string) => Promise<void>;
}

const DemoContext = createContext<DemoContextValue | null>(null);

function randomHash(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(32)), (value) => value.toString(16).padStart(2, "0")).join("");
}

function touchProject(project: Project): Project {
  return {
    ...project,
    stateVersion: project.stateVersion + 1,
    scenario: project.scenario ? { ...project.scenario, isStale: true } : null,
  };
}

/**
 * Provider global de sessão, tema, projetos e sincronização com o Core PM / modo demonstração.
 */
export function DemoProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<DemoState>(() => (isMockMode ? createInitialDemoState() : createEmptyState()));
  const [session, setSession] = useState<Session | null>(null);
  const [hydrated, setHydrated] = useState(false);
  const [sessionNotice, setSessionNotice] = useState<string | null>(null);
  const [theme, setTheme] = useState<Theme>("light");
  const [runningSimulationId, setRunningSimulationId] = useState<string | null>(null);
  const simPollAbortRef = useRef<AbortController | null>(null);

  useEffect(() => () => {
    simPollAbortRef.current?.abort();
  }, []);

  useEffect(() => {
    try {
      const savedSession = window.localStorage.getItem("tatica.session");
      const savedToken = window.localStorage.getItem("tatica.jwt");
      const savedDemo = window.localStorage.getItem("tatica.demo");
      const savedTheme = window.localStorage.getItem("tatica.theme");
      if (savedSession && savedToken) {
        const parsed = parseSessionSafe(savedSession);
        if (parsed) setSession({ ...parsed, token: savedToken });
      }
      if (isMockMode && savedDemo) {
        const parsed = parseDemoStateSafe(savedDemo);
        if (parsed) setState(parsed);
      }
      if (savedTheme === "dark") setTheme("dark");
    } catch {
      window.localStorage.removeItem("tatica.session");
      window.localStorage.removeItem("tatica.jwt");
    } finally {
      setHydrated(true);
    }
  }, []);

  useEffect(() => {
    if (isMockMode) return;
    if (!session?.token) {
      setState(createEmptyState());
      return;
    }
    const controller = new AbortController();
    let cancelled = false;
    void apiRequest<{ id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean }>("/api/v1/auth/me", { signal: controller.signal })
      .then((me) => {
        if (cancelled) return;
        setSession((current) => {
          if (!current) return current;
          const next: Session = {
            ...current,
            name: me.name || current.name,
            avatarDataUrl: me.avatar_data_url,
            githubUsername: me.github_username,
            githubConnected: me.github_connected,
          };
          const { avatarDataUrl: _omit, ...light } = next;
          window.localStorage.setItem("tatica.session", JSON.stringify(light));
          return next;
        });
      })
      .catch(() => {});
    void apiRequest<ApiProject[]>("/api/v1/projects", { signal: controller.signal })
      .then((apiProjects) => {
        if (cancelled) return;
        const mapped = Array.isArray(apiProjects) ? apiProjects.map(mapApiProjectToProject) : [];
        setState((current) => ({ ...current, projects: mapped }));
      })
      .catch(() => {
        if (!cancelled) setState(createEmptyState());
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [session?.token]);

  useEffect(() => {
    if (!hydrated) return;
    document.documentElement.classList.toggle("dark", theme === "dark");
    document.documentElement.style.colorScheme = theme;
    window.localStorage.setItem("tatica.theme", theme);
  }, [theme, hydrated]);

  useEffect(() => {
    if (hydrated && isMockMode) window.localStorage.setItem("tatica.demo", JSON.stringify(state));
  }, [state, hydrated]);

  useEffect(() => {
    const handleUnauthorized = () => {
      setSession(null);
      if (!isMockMode) setState(createEmptyState());
      setSessionNotice("Sua sessão expirou. Entre novamente para continuar.");
    };
    window.addEventListener("tatica:unauthorized", handleUnauthorized);
    return () => window.removeEventListener("tatica:unauthorized", handleUnauthorized);
  }, []);

  const requirePermission = (permission: Permission, projectId?: string) => {
    // Fail-closed: when projectId is specified, never fall back to global session.role (GF-07).
    const effectiveRole = projectId
      ? state.projects.find((p) => p.id === projectId)?.userRole ?? null
      : session?.role ?? null;
    if (!session || !can(effectiveRole, permission)) {
      throw new ApiError(403, "Esta ação exige um papel com permissão para essa operação.");
    }
  };

  const value = useMemo<DemoContextValue>(() => ({
    state,
    session,
    hydrated,
    sessionNotice,
    theme,
    runningSimulationId,
    login: async (email, password, role) => {
      if (!email.includes("@")) throw new ApiError(400, "Informe um e-mail válido.");
      if (password.length < 4) throw new ApiError(400, "A senha deve ter pelo menos 4 caracteres.");
      let nextSession: Session;
      if (!isMockMode) {
        const res = await apiRequest<{ token: string; user: { id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean } }>("/api/v1/auth/login", {
          method: "POST",
          body: JSON.stringify({ email, password }),
        });
        nextSession = {
          sub: res.user.id, name: res.user.name, email: res.user.email, role: res.user.role,
          token: res.token, avatarDataUrl: res.user.avatar_data_url, githubUsername: res.user.github_username,
          githubConnected: res.user.github_connected,
        };
      } else {
        const names: Record<Role, string> = { MANAGER: "Marina Costa", DEVELOPER: "Lucas Almeida", AUDITOR: "Beatriz Reis" };
        const sub = `usr_${role.toLowerCase()}_01`;
        const header = window.btoa(JSON.stringify({ alg: "HS256", typ: "JWT" }));
        const payload = window.btoa(JSON.stringify({ sub, role, exp: 9999999999 }));
        nextSession = { sub, name: names[role], email, role, token: `${header}.${payload}.demo_signature` };
      }
      window.localStorage.setItem("tatica.jwt", nextSession.token);
      // GF-09: never store large base64 avatarDataUrl in localStorage
      const { avatarDataUrl: _omit, ...lightSession } = nextSession;
      window.localStorage.setItem("tatica.session", JSON.stringify(lightSession));
      setSession(nextSession);
      setSessionNotice(null);
    },
    register: async (name, email, password, role) => {
      if (!name.trim()) throw new ApiError(400, "Informe seu nome.");
      if (!email.includes("@")) throw new ApiError(400, "Informe um e-mail válido.");
      if (password.length < 8) throw new ApiError(400, "A senha deve ter pelo menos 8 caracteres.");
      let nextSession: Session;
      if (!isMockMode) {
        const res = await apiRequest<{ token: string; user: { id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean } }>("/api/v1/auth/register", {
          method: "POST",
          body: JSON.stringify({ name: name.trim(), email, password }),
        });
        nextSession = {
          sub: res.user.id, name: res.user.name, email: res.user.email, role: res.user.role,
          token: res.token, avatarDataUrl: res.user.avatar_data_url, githubUsername: res.user.github_username,
          githubConnected: res.user.github_connected,
        };
      } else {
        const sub = crypto.randomUUID();
        nextSession = { sub, name: name.trim(), email, role: role ?? "MANAGER", token: "demo.local.token" };
      }
      window.localStorage.setItem("tatica.jwt", nextSession.token);
      const { avatarDataUrl: _omit, ...lightSession } = nextSession;
      window.localStorage.setItem("tatica.session", JSON.stringify(lightSession));
      setSession(nextSession);
      setSessionNotice(null);
    },
    startOAuth: async (provider, mode = "login") => {
      let qs = "";
      if (provider === "github" && mode === "connect") {
        qs = "?mode=connect";
      }
      const res = await apiRequest<{ auth_url: string; state: string }>(`/api/v1/auth/oauth/${provider}/start${qs}`);
      window.sessionStorage.setItem(`tatica.oauth_state.${provider}`, res.state);
      window.location.assign(res.auth_url);
    },
    applyOAuthSession: (token, user) => {
      const nextSession: Session = {
        sub: user.id,
        name: user.name,
        email: user.email,
        role: user.role,
        token,
        avatarDataUrl: user.avatar_data_url,
        githubUsername: user.github_username,
        githubConnected: user.github_connected,
      };
      window.localStorage.setItem("tatica.jwt", nextSession.token);
      const { avatarDataUrl: _omit, ...lightSession } = nextSession;
      window.localStorage.setItem("tatica.session", JSON.stringify(lightSession));
      setSession(nextSession);
      setSessionNotice(null);
    },
    applyGitHubConnectedUser: (user) => {
      setSession((current) => {
        if (!current) return current;
        const next: Session = {
          ...current,
          name: user.name || current.name,
          avatarDataUrl: user.avatar_data_url ?? current.avatarDataUrl,
          githubUsername: user.github_username,
          githubConnected: user.github_connected ?? true,
        };
        const { avatarDataUrl: _omit, ...light } = next;
        window.localStorage.setItem("tatica.session", JSON.stringify(light));
        return next;
      });
    },
    refreshProjects: async () => {
      if (isMockMode || !session?.token) return;
      const apiProjects = await apiRequest<ApiProject[]>("/api/v1/projects");
      const mapped = Array.isArray(apiProjects) ? apiProjects.map(mapApiProjectToProject) : [];
      setState((current) => ({ ...current, projects: mapped }));
    },
    deleteProject: async (projectId) => {
      if (!isMockMode && session?.token) {
        await apiRequest(`/api/v1/projects/${projectId}`, { method: "DELETE" });
      }
      setState((current) => removeProjectFromState(current, projectId));
    },
    leaveProject: async (projectId) => {
      if (!isMockMode && session?.token) {
        await apiRequest(`/api/v1/projects/${projectId}/leave`, { method: "POST" });
      }
      setState((current) => removeProjectFromState(current, projectId));
    },
    loadProjectDetails: async (projectId) => {
      if (isMockMode || !session?.token || !projectId) return;
      const [tasksRes, depsRes, propsRes, draftsRes, logsRes, eventsRes, ciEventsRes, historyRes] = await Promise.all([
        apiRequest<{ items?: ApiTask[] } | ApiTask[]>(`/api/v1/projects/${projectId}/tasks?limit=100&offset=0`).catch(() => []),
        apiRequest<ApiDependency[]>(`/api/v1/projects/${projectId}/dependencies`).catch(() => []),
        apiRequest<ApiProposal[]>(`/api/v1/projects/${projectId}/proposals`).catch(() => []),
        apiRequest<ApiDraftRisk[]>(`/api/v1/projects/${projectId}/draft-risks`).catch(() => []),
        apiRequest<ApiAuditLog[]>(`/api/v1/projects/${projectId}/audit-logs`).catch(() => []),
        apiRequest<ApiProjectEvent[]>(`/api/v1/projects/${projectId}/events`).catch(() => []),
        apiRequest<ApiProjectEvent[]>(`/api/v1/projects/${projectId}/events?event_type=CI_FAILURE&limit=20`).catch(() => []),
        apiRequest<ApiSimulationHistoryRow[]>(`/api/v1/projects/${projectId}/simulations/history`).catch(() => []),
      ]);
      const mappedHistory = mapApiHistoryToItems(Array.isArray(historyRes) ? historyRes : []);
      const rawTasks = Array.isArray(tasksRes) ? tasksRes : (tasksRes.items ?? []);
      const mappedTasks = rawTasks.map((t) => ({
        id: t.id,
        projectId: t.project_id || projectId,
        externalKey: t.external_key || "#0",
        titleSanitized: t.title_sanitized,
        status: t.status,
        progress: Math.round((t.progress_c ?? 0) * 100),
        optimistic: t.t_o,
        mostLikely: t.t_m,
        pessimistic: t.t_p,
        totalFloat: 0,
        criticalityIndex: 0,
        risks: [],
      }));
      const mappedDeps = (Array.isArray(depsRes) ? depsRes : []).map((d, idx) => ({
        id: `${projectId}-dep-${idx}-${d.pred_id}-${d.succ_id}`,
        projectId,
        predecessorId: d.pred_id,
        successorId: d.succ_id,
        type: "FS" as const,
      }));
      const mappedProposals = (Array.isArray(propsRes) ? propsRes : []).map((p) => mapApiProposalToProposal(p, projectId));
      const mappedDrafts = (Array.isArray(draftsRes) ? draftsRes : []).map((d) => mapApiDraftToDraftRisk(d, projectId));
      const mappedLogs = (Array.isArray(logsRes) ? logsRes : []).map((l) => ({
        id: `${projectId}-log-${l.seq}`,
        projectId: l.project_id || projectId,
        seq: l.seq,
        createdAt: l.timestamp || new Date().toISOString(),
        actorId: l.actor_id || "system",
        actionType: l.action_type || "AUDIT_EVENT",
        payloadCanonical: l.payload_canonical || "{}",
        prevHash: l.prev_hash || "",
        hash: l.hash || "",
      }));
      const mappedEvents = (Array.isArray(eventsRes) ? eventsRes : []).map((e) => ({
        id: e.id,
        projectId: e.project_id || projectId,
        taskId: e.task_id ?? undefined,
        deliveryId: e.delivery_id,
        type: e.event_type,
        observedAt: e.observed_at,
        payloadMeta: parseEventMetaSafe(e.payload_meta),
      }));
      const mappedCIAlerts = mapEventsToCIAlerts(Array.isArray(ciEventsRes) ? ciEventsRes : []);
      const latestHist = selectLatestHistoryItem(mappedHistory);
      setState((current) => ({
        ...current,
        projects: current.projects.map((p) => {
          if (p.id !== projectId) return p;
          const hydratedScenario = latestHist && !p.scenario ? historyItemToScenario(latestHist, p.stateVersion) : p.scenario;
          return { ...p, scenario: hydratedScenario, simulationHistory: mappedHistory, ciAlerts: mappedCIAlerts };
        }),
        tasks: [...current.tasks.filter((t) => t.projectId !== projectId), ...mappedTasks],
        dependencies: [...current.dependencies.filter((d) => d.projectId !== projectId), ...mappedDeps],
        proposals: [...current.proposals.filter((p) => p.projectId !== projectId), ...mappedProposals],
        draftRisks: [...current.draftRisks.filter((d) => d.projectId !== projectId), ...mappedDrafts],
        auditLogs: [...current.auditLogs.filter((l) => l.projectId !== projectId), ...mappedLogs],
        events: [...current.events.filter((ev) => ev.projectId !== projectId), ...mappedEvents],
      }));
    },
    updateProfile: async (input) => {
      if (!session) throw new ApiError(401, "Sessão não encontrada.");
      if (!isMockMode) {
        const bodyPayload: Record<string, unknown> = {
          name: input.name,
          github_username: input.githubUsername ?? "",
          current_password: input.currentPassword ?? "",
          new_password: input.newPassword ?? "",
        };
        if (input.avatarDataUrl !== undefined) {
          bodyPayload["avatar_data_url"] = input.avatarDataUrl;
        }
        const res = await apiRequest<{ id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean }>("/api/v1/users/me", {
          method: "PATCH",
          body: JSON.stringify(bodyPayload),
        });
        const next: Session = {
          ...session,
          name: res.name,
          avatarDataUrl: res.avatar_data_url,
          githubUsername: res.github_username,
          githubConnected: res.github_connected ?? session.githubConnected,
        };
        const { avatarDataUrl: _omit, ...light } = next;
        window.localStorage.setItem("tatica.session", JSON.stringify(light));
        setSession(next);
        return res.name;
      }
      const nextAvatar = input.avatarDataUrl !== undefined ? input.avatarDataUrl : session.avatarDataUrl;
      const next: Session = { ...session, name: input.name, avatarDataUrl: nextAvatar, githubUsername: input.githubUsername };
      const { avatarDataUrl: _omit, ...light } = next;
      window.localStorage.setItem("tatica.session", JSON.stringify(light));
      setSession(next);
      return next.name;
    },
    syncGitHubName: async () => {
      if (!session) throw new ApiError(401, "Sessão não encontrada.");
      if (isMockMode) return session.name;
      const res = await apiRequest<{ id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string; github_connected?: boolean }>("/api/v1/users/me/sync-github-name", {
        method: "POST",
      });
      const next: Session = {
        ...session,
        name: res.name,
        avatarDataUrl: res.avatar_data_url ?? session.avatarDataUrl,
        githubUsername: res.github_username ?? session.githubUsername,
        githubConnected: res.github_connected ?? session.githubConnected,
      };
      const { avatarDataUrl: _omit, ...light } = next;
      window.localStorage.setItem("tatica.session", JSON.stringify(light));
      setSession(next);
      return res.name;
    },
    logout: () => {
      simPollAbortRef.current?.abort();
      window.localStorage.removeItem("tatica.jwt");
      window.localStorage.removeItem("tatica.session");
      setSession(null);
      if (!isMockMode) setState(createEmptyState());
    },
    toggleTheme: () => setTheme((current) => current === "light" ? "dark" : "light"),
    resetDemo: () => {
      if (!isMockMode) return;
      const initial = createInitialDemoState();
      setState(initial);
      window.localStorage.setItem("tatica.demo", JSON.stringify(initial));
    },
    createProject: (input) => {
      requirePermission("CREATE_PROJECT");
      if (input.name.trim().length < 1 || input.name.trim().length > 200) {
        throw new ApiError(400, "O nome deve ter entre 1 e 200 caracteres.");
      }
      if (!Number.isFinite(input.targetDays) || input.targetDays <= 0) {
        throw new ApiError(400, "A meta contratual deve ser maior que zero.");
      }
      const id = crypto.randomUUID();
      setState((current) => ({
        ...current,
        projects: [...current.projects, {
          id,
          name: input.name.trim(),
          code: `PRJ-${String(current.projects.length + 1).padStart(2, "0")}`,
          description: "Novo projeto · aguardando decomposição da WBS",
          targetDays: input.targetDays,
          cRev: input.cRev,
          lambda: input.lambda,
          stateVersion: 1,
          baselineVersion: 1,
          repository: "Integração GitHub pendente",
          lastSyncAt: new Date().toISOString(),
          syncStatus: "SYNCED",
          scenario: null,
        }],
      }));
      return id;
    },
    createTask: (input, taskId) => {
      requirePermission("EDIT_TASKS", input.projectId);
      if (!input.title.trim() || input.title.trim().length > MAX_TASK_TITLE_LEN) {
        throw new ApiError(400, "O título deve ter entre 1 e 120 caracteres.");
      }
      const pertError = validatePert(input.optimistic, input.mostLikely, input.pessimistic);
      if (pertError) throw new ApiError(400, pertError);
      const nextId = taskId ?? crypto.randomUUID();
      if (!isMockMode) {
        void apiRequest(`/api/v1/projects/${input.projectId}/tasks`, {
          method: "POST",
          body: JSON.stringify({
            id: nextId,
            external_key: input.externalKey.trim() || `#${state.tasks.length + 101}`,
            title_sanitized: input.title.trim(),
            t_o: input.optimistic,
            t_m: input.mostLikely,
            t_p: input.pessimistic,
            progress_c: Math.min(1, Math.max(0, input.progress / 100)),
            status: input.status,
          }),
        }).catch(() => {});
      }
      setState((current) => ({
        ...current,
        projects: current.projects.map((project) => project.id === input.projectId ? touchProject(project) : project),
        tasks: [...current.tasks.filter((task) => task.id !== taskId), {
          id: nextId,
          projectId: input.projectId,
          externalKey: input.externalKey.trim() || `#${current.tasks.length + 101}`,
          titleSanitized: input.title.trim(),
          status: input.status,
          progress: Math.min(100, Math.max(0, input.progress)),
          optimistic: input.optimistic,
          mostLikely: input.mostLikely,
          pessimistic: input.pessimistic,
          totalFloat: current.tasks.find((task) => task.id === taskId)?.totalFloat ?? 0,
          criticalityIndex: current.tasks.find((task) => task.id === taskId)?.criticalityIndex ?? 0,
          risks: current.tasks.find((task) => task.id === taskId)?.risks ?? [],
        }],
      }));
    },
    addDependency: (projectId, predecessorId, successorId) => {
      requirePermission("MANAGE_DEPENDENCIES", projectId);
      if (!state.tasks.some((task) => task.id === predecessorId && task.projectId === projectId) || !state.tasks.some((task) => task.id === successorId && task.projectId === projectId)) throw new ApiError(400, "As tarefas devem pertencer ao mesmo projeto.");
      const projectDependencies = state.dependencies.filter((dependency) => dependency.projectId === projectId);
      if (wouldCreateCycle(projectDependencies, predecessorId, successorId)) {
        throw new ApiError(400, "Dependência rejeitada: a relação criaria um ciclo no DAG ou já existe.");
      }
      if (!isMockMode) {
        void apiRequest(`/api/v1/projects/${projectId}/dependencies`, {
          method: "POST",
          body: JSON.stringify({ pred_id: predecessorId, succ_id: successorId }),
        }).catch(() => {});
      }
      setState((current) => ({
        ...current,
        projects: current.projects.map((project) => project.id === projectId ? touchProject(project) : project),
        dependencies: [...current.dependencies, {
          id: crypto.randomUUID(), projectId, predecessorId, successorId, type: "FS",
        }],
      }));
    },
    runSimulation: async (projectId) => {
      const project = state.projects.find((item) => item.id === projectId);
      if (!project) throw new ApiError(404, "Projeto não encontrado.");
      const projectTasks = state.tasks.filter((task) => task.projectId === projectId);
      if (projectTasks.length === 0) throw new ApiError(400, "Adicione ao menos uma tarefa antes de simular.");
      setRunningSimulationId(projectId);
      if (!isMockMode) {
        simPollAbortRef.current?.abort();
        const ctrl = new AbortController();
        simPollAbortRef.current = ctrl;
        try {
          const initial = await apiRequest<ApiSimulationResp>(`/api/v1/projects/${projectId}/simulations`, {
            method: "POST",
            body: JSON.stringify({}),
          });
          let sim = initial;
          if (initial.job_id && (initial.status === "QUEUED" || initial.status === "RUNNING")) {
            const done = await pollSimulationJob(projectId, initial.job_id, { signal: ctrl.signal });
            if (!done.scenario) throw new ApiError(500, "O worker concluiu sem retornar o cenário.");
            sim = done.scenario;
          }
          if (ctrl.signal.aborted) return;
          setState((current) => ({
            ...current,
            tasks: current.tasks.map((t) => {
              if (t.projectId !== projectId) return t;
              const ci = sim.crit_indices?.[t.id];
              return ci !== undefined ? { ...t, criticalityIndex: Math.round(ci * 100) } : t;
            }),
            projects: current.projects.map((item) => item.id !== projectId ? item : {
              ...item,
              scenario: mapApiSimulationToScenario(sim, item.stateVersion),
            }),
          }));
          const histRes = await apiRequest<ApiSimulationHistoryRow[]>(`/api/v1/projects/${projectId}/simulations/history`, { signal: ctrl.signal }).catch(() => null);
          if (ctrl.signal.aborted) return;
          if (Array.isArray(histRes)) {
            const mappedHistory = mapApiHistoryToItems(histRes);
            setState((current) => ({
              ...current,
              projects: current.projects.map((item) => item.id === projectId ? { ...item, simulationHistory: mappedHistory } : item),
            }));
          }
          return;
        } catch (err) {
          if (err instanceof DOMException && err.name === "AbortError") return;
          throw err;
        } finally {
          if (simPollAbortRef.current === ctrl) simPollAbortRef.current = null;
          setRunningSimulationId(null);
        }
      }
      await new Promise((resolve) => window.setTimeout(resolve, 1100));
      setState((current) => ({
        ...current,
        projects: current.projects.map((item) => {
          if (item.id !== projectId) return item;
          let scenario: Scenario;
          if (item.scenario) {
            scenario = {
              ...item.scenario,
              isStale: false,
              simulatedStateVersion: item.stateVersion,
              simulatedAt: new Date().toISOString(),
            };
          } else {
            const expected = projectTasks.reduce((sum, task) => sum + (task.optimistic + 4 * task.mostLikely + task.pessimistic) / 6, 0);
            const cpm = Math.max(1, expected / Math.min(2, projectTasks.length));
            scenario = {
              tCpm: cpm,
              meanF: cpm * DEMO_MEAN_FACTOR,
              mcseMean: 0.012,
              p50: cpm * DEMO_P50_FACTOR,
              p85: cpm * DEMO_P85_FACTOR,
              p95: cpm * DEMO_P95_FACTOR,
              isStale: false,
              simulatedStateVersion: item.stateVersion,
              simulatedAt: new Date().toISOString(),
              distribution: [3, 8, 16, 29, 48, 73, 100, 88, 64, 39, 20, 8],
              alerts: cpm * DEMO_P85_FACTOR > item.targetDays ? [{
                id: crypto.randomUUID(),
                type: "P85_EXCEEDS_TARGET",
                severity: "critical",
                title: "Margem tática acima da meta contratual",
                description: `P85 estimado em ${(cpm * DEMO_P85_FACTOR).toFixed(2)} d.u., acima da meta de ${item.targetDays.toFixed(2)} d.u.`,
              }] : [],
            };
          }
          return { ...item, scenario };
        }),
      }));
      setRunningSimulationId(null);
    },
    approveProposal: async (proposalId, confirmed, justification) => {
      const proposal = state.proposals.find((item) => item.id === proposalId);
      const project = proposal ? state.projects.find((item) => item.id === proposal.projectId) : null;
      if (!proposal || !project || !session) throw new ApiError(404, "Proposta não encontrada.");
      requirePermission("APPROVE_PROPOSALS", project.id);
      const effectiveRole = project.userRole;
      if (!effectiveRole) throw new ApiError(403, "Esta ação exige um papel com permissão para essa operação.");
      const reason = approvalBlockReason(proposal, project.stateVersion, project.scenario?.p85 ?? 0, effectiveRole, confirmed, justification);
      if (reason) throw new ApiError(400, reason);
      if (!isMockMode) {
        await decideProposalRequest({ projectId: project.id, proposalId, decision: "APPROVED", confirmed, justification });
        await Promise.all([value.refreshProjects(), value.loadProjectDetails(project.id)]);
        return;
      }
      setState((current) => {
        const nextStateVersion = project.stateVersion + 1;
        const nextLog = {
          id: crypto.randomUUID(), projectId: project.id, seq: Math.max(0, ...current.auditLogs.map((log) => log.seq)) + 1,
          createdAt: new Date().toISOString(), actorId: session.sub, actionType: "PROPOSAL_APPROVED",
          prevHash: current.auditLogs[0]?.hash ?? randomHash(), hash: randomHash(),
          payloadCanonical: JSON.stringify({ proposal_id: proposalId, state_version: nextStateVersion, justification: justification.trim() || null }),
        };
        return {
          ...current,
          projects: current.projects.map((item) => item.id === project.id ? {
            ...touchProject(item),
            baselineVersion: proposal.actionType === "UPDATE_PROJECT_BASELINE" ? item.baselineVersion + 1 : item.baselineVersion,
          } : item),
          proposals: current.proposals.map((item) => {
            if (item.id === proposalId) return { ...item, status: "APPROVED" };
            if (item.projectId === project.id && item.status === "PENDING_APPROVAL" && item.baseStateVersion < nextStateVersion) {
              return { ...item, status: "STALE" };
            }
            return item;
          }),
          auditLogs: [nextLog, ...current.auditLogs],
        };
      });
    },
    rejectProposal: async (proposalId) => {
      const proposal = state.proposals.find((item) => item.id === proposalId);
      if (!proposal || !session) throw new ApiError(404, "Proposta não encontrada.");
      requirePermission("APPROVE_PROPOSALS", proposal.projectId);
      if (proposal.status === "APPROVED" || proposal.status === "REJECTED") {
        throw new ApiError(400, "Esta proposta já foi decidida.");
      }
      if (!isMockMode) {
        await decideProposalRequest({ projectId: proposal.projectId, proposalId, decision: "REJECTED" });
        await value.loadProjectDetails(proposal.projectId);
        return;
      }
      setState((current) => ({
        ...current,
        proposals: current.proposals.map((item) => item.id === proposalId ? { ...item, status: "REJECTED" } : item),
        auditLogs: [{
          id: crypto.randomUUID(), projectId: proposal.projectId, seq: Math.max(0, ...current.auditLogs.map((log) => log.seq)) + 1,
          createdAt: new Date().toISOString(), actorId: session.sub, actionType: "PROPOSAL_REJECTED",
          prevHash: current.auditLogs[0]?.hash ?? randomHash(), hash: randomHash(),
          payloadCanonical: JSON.stringify({ proposal_id: proposalId, rejected_by: session.sub }),
        }, ...current.auditLogs],
      }));
    },
    promoteDraft: async (draftId) => {
      const draft = state.draftRisks.find((item) => item.id === draftId);
      if (!draft || draft.status !== "DRAFT") throw new ApiError(404, "Rascunho ativo não encontrado.");
      requirePermission("PROMOTE_RISKS", draft.projectId);
      const project = state.projects.find((item) => item.id === draft.projectId);
      if (!project) throw new ApiError(404, "Projeto não encontrado.");
      if (isDraftExpired(draft.createdStateVersion, project.stateVersion, draft.expiresAt)) throw new ApiError(400, "Este rascunho expirou e não pode ser promovido.");
      if (!isMockMode) {
        await decideDraftRiskRequest({ projectId: draft.projectId, draftId, decision: "PROMOTED" });
        await value.loadProjectDetails(draft.projectId);
        return;
      }
      setState((current) => ({
        ...current,
        draftRisks: current.draftRisks.map((item) => item.id === draftId ? { ...item, status: "PROMOTED" } : item),
        proposals: [{
          id: crypto.randomUUID(), projectId: draft.projectId, actionType: "ACTIVATE_OR_MITIGATE_RISK",
          trigger: "DRAFT_RISK_PROMOTED", status: "PENDING_APPROVAL", baseStateVersion: project.stateVersion,
          createdAt: new Date().toISOString(), summary: `Avaliar risco · ${draft.title}`, warning: null, empiricalEvent: false,
          diff: [
            { target: "Novo risco", parameter: "Probabilidade", before: "0,00", after: draft.suggestedProbability.toFixed(2).replace(".", ",") },
            { target: "Novo risco", parameter: "Impacto (Δ d.u.)", before: "0,00", after: draft.suggestedImpact.toFixed(2).replace(".", ",") },
          ],
          impact: { p50: 0, p85: 0, p95: 0, mean: 0, criticality: [] },
          rationale: draft.descriptionPlain,
        }, ...current.proposals],
      }));
    },
    discardDraft: async (draftId) => {
      const draft = state.draftRisks.find((item) => item.id === draftId);
      if (!draft) throw new ApiError(404, "Rascunho não encontrado.");
      requirePermission("PROMOTE_RISKS", draft.projectId);
      if (!isMockMode) {
        await decideDraftRiskRequest({ projectId: draft.projectId, draftId, decision: "REJECTED" });
        await value.loadProjectDetails(draft.projectId);
        return;
      }
      setState((current) => ({
        ...current,
        draftRisks: current.draftRisks.map((item) => item.id === draftId ? { ...item, status: "REJECTED" } : item),
      }));
    },
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [state, session, hydrated, sessionNotice, theme, runningSimulationId]);

  return <DemoContext.Provider value={value}>{children}</DemoContext.Provider>;
}

/**
 * Hook de acesso ao contexto global do Tática (`DemoProvider`).
 */
export function useDemo(): DemoContextValue {
  const context = useContext(DemoContext);
  if (!context) throw new Error(`useDemo deve ser usado dentro de DemoProvider (received=${String(context)}, expected=DemoContextValue).`);
  return context;
}
