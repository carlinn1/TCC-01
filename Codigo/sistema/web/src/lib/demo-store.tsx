import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { createInitialDemoState } from "@/lib/demo-data";
import { ApiError, apiRequest, isMockMode } from "@/lib/api-client";
import { approvalBlockReason, can, isDraftExpired, validatePert, wouldCreateCycle, type Permission } from "@/lib/governance";
import type {
  DemoState,
  NewProjectInput,
  NewTaskInput,
  Project,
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

interface ApiProposal {
  id: string;
  project_id: string;
  action_type: "UPDATE_TASK_ESTIMATES" | "MODIFY_DEPENDENCY_GRAPH" | "ACTIVATE_OR_MITIGATE_RISK" | "UPDATE_PROJECT_BASELINE";
  category: number;
  base_state_version: number;
  summary: string;
  raw_rationale_unverified: string;
  delta_p50: number;
  delta_p85: number;
  delta_p95: number;
  status: "PENDING_APPROVAL" | "APPROVED" | "REJECTED" | "STALE" | "EXPIRED";
  created_at: string;
}

interface ApiDraftRisk {
  id: string;
  project_id: string;
  title: string;
  probability: number;
  impact_days: number;
  base_state_version: number;
  status: "ACTIVE" | "PROMOTED" | "REJECTED" | "EXPIRED";
  created_at: string;
  expires_at: string;
}

interface ApiProjectEvent {
  id: string;
  project_id: string;
  delivery_id: string;
  event_type: "PR_READY_FOR_REVIEW" | "PR_MERGED" | "PR_ABANDONED" | "ISSUE_CANCELLED" | "CI_FAILURE";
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

interface ApiSimulationResp {
  t_cpm: number;
  mean_f: number;
  mcse_mean: number;
  p50: number;
  p85: number;
  p95: number;
  crit_indices?: Record<string, number>;
  distribution?: number[];
  alerts?: Array<{ type: "P85_EXCEEDS_TARGET" | "HIGH_CRITICALITY_INDEX"; severity: "critical" | "warning"; message: string; task_id?: string }>;
}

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
  approveProposal: (proposalId: string, confirmed: boolean, justification: string) => void;
  rejectProposal: (proposalId: string) => void;
  promoteDraft: (draftId: string) => void;
  discardDraft: (draftId: string) => void;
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

export function DemoProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<DemoState>(() => (isMockMode ? createInitialDemoState() : createEmptyState()));
  const [session, setSession] = useState<Session | null>(null);
  const [hydrated, setHydrated] = useState(false);
  const [sessionNotice, setSessionNotice] = useState<string | null>(null);
  const [theme, setTheme] = useState<Theme>("light");
  const [runningSimulationId, setRunningSimulationId] = useState<string | null>(null);

  useEffect(() => {
    try {
      const savedSession = window.localStorage.getItem("tatica.session");
      const savedToken = window.localStorage.getItem("tatica.jwt");
      const savedDemo = window.localStorage.getItem("tatica.demo");
      const savedTheme = window.localStorage.getItem("tatica.theme");
      if (savedSession && savedToken) {
        const parsed = JSON.parse(savedSession) as Session;
        if (["MANAGER", "DEVELOPER", "AUDITOR"].includes(parsed.role)) {
          setSession({ ...parsed, token: savedToken });
        }
      }
      if (isMockMode && savedDemo) {
        const parsed = JSON.parse(savedDemo) as DemoState;
        if (Array.isArray(parsed.projects) && Array.isArray(parsed.tasks)) setState(parsed);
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
      const qs = provider === "github" && mode === "connect" ? "?mode=connect" : "";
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
      setState((current) => ({
        ...current,
        projects: current.projects.filter((p) => p.id !== projectId),
        tasks: current.tasks.filter((t) => t.projectId !== projectId),
        dependencies: current.dependencies.filter((d) => d.projectId !== projectId),
        proposals: current.proposals.filter((p) => p.projectId !== projectId),
        draftRisks: current.draftRisks.filter((d) => d.projectId !== projectId),
        events: current.events.filter((e) => e.projectId !== projectId),
        auditLogs: current.auditLogs.filter((l) => l.projectId !== projectId),
      }));
    },
    leaveProject: async (projectId) => {
      if (!isMockMode && session?.token) {
        await apiRequest(`/api/v1/projects/${projectId}/leave`, { method: "POST" });
      }
      setState((current) => ({
        ...current,
        projects: current.projects.filter((p) => p.id !== projectId),
        tasks: current.tasks.filter((t) => t.projectId !== projectId),
        dependencies: current.dependencies.filter((d) => d.projectId !== projectId),
        proposals: current.proposals.filter((p) => p.projectId !== projectId),
        draftRisks: current.draftRisks.filter((d) => d.projectId !== projectId),
        events: current.events.filter((e) => e.projectId !== projectId),
        auditLogs: current.auditLogs.filter((l) => l.projectId !== projectId),
      }));
    },
    loadProjectDetails: async (projectId) => {
      if (isMockMode || !session?.token || !projectId) return;
      const [tasksRes, depsRes, propsRes, draftsRes, logsRes, eventsRes] = await Promise.all([
        apiRequest<{ items?: ApiTask[] } | ApiTask[]>(`/api/v1/projects/${projectId}/tasks?limit=100&offset=0`).catch(() => []),
        apiRequest<ApiDependency[]>(`/api/v1/projects/${projectId}/dependencies`).catch(() => []),
        apiRequest<ApiProposal[]>(`/api/v1/projects/${projectId}/proposals`).catch(() => []),
        apiRequest<ApiDraftRisk[]>(`/api/v1/projects/${projectId}/draft-risks`).catch(() => []),
        apiRequest<ApiAuditLog[]>(`/api/v1/projects/${projectId}/audit-logs`).catch(() => []),
        apiRequest<ApiProjectEvent[]>(`/api/v1/projects/${projectId}/events`).catch(() => []),
      ]);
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
      const mappedProposals = (Array.isArray(propsRes) ? propsRes : []).map((p) => ({
        id: p.id,
        projectId: p.project_id || projectId,
        actionType: p.action_type,
        trigger: "Assistente IA",
        status: p.status,
        baseStateVersion: p.base_state_version,
        createdAt: p.created_at,
        summary: p.summary,
        warning: null,
        empiricalEvent: false,
        diff: [{ target: "Baseline", parameter: "Resumo IA", before: "Atual", after: p.summary }],
        impact: {
          p50: p.delta_p50,
          p85: p.delta_p85,
          p95: p.delta_p95,
          mean: p.delta_p50,
          criticality: [],
        },
        rationale: p.raw_rationale_unverified,
      }));
      const mappedDrafts = (Array.isArray(draftsRes) ? draftsRes : []).map((d) => ({
        id: d.id,
        projectId: d.project_id || projectId,
        title: d.title,
        descriptionPlain: d.title,
        suggestedProbability: d.probability,
        suggestedImpact: d.impact_days,
        status: d.status === "REJECTED" || d.status === "EXPIRED" ? ("DISCARDED" as const) : d.status,
        createdStateVersion: d.base_state_version,
        createdAt: d.created_at,
        expiresAt: d.expires_at,
        source: "Assistente IA",
      }));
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
      const mappedEvents = (Array.isArray(eventsRes) ? eventsRes : []).map((e) => {
        let meta: Record<string, string | number> = {};
        try {
          meta = JSON.parse(e.payload_meta) as Record<string, string | number>;
        } catch {
          meta = { raw: e.payload_meta };
        }
        return {
          id: e.id,
          projectId: e.project_id || projectId,
          deliveryId: e.delivery_id,
          type: e.event_type,
          observedAt: e.observed_at,
          payloadMeta: meta,
        };
      });
      setState((current) => ({
        ...current,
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
      if (!input.title.trim() || input.title.trim().length > 120) {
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
        try {
          const sim = await apiRequest<ApiSimulationResp>(`/api/v1/projects/${projectId}/simulations`, {
            method: "POST",
            body: JSON.stringify({}),
          });
          setState((current) => ({
            ...current,
            tasks: current.tasks.map((t) => {
              if (t.projectId !== projectId) return t;
              const ci = sim.crit_indices?.[t.id];
              return ci !== undefined ? { ...t, criticalityIndex: Math.round(ci * 100) } : t;
            }),
            projects: current.projects.map((item) => item.id !== projectId ? item : {
              ...item,
              scenario: {
                tCpm: sim.t_cpm,
                meanF: sim.mean_f,
                mcseMean: sim.mcse_mean,
                p50: sim.p50,
                p85: sim.p85,
                p95: sim.p95,
                isStale: false,
                simulatedStateVersion: item.stateVersion,
                simulatedAt: new Date().toISOString(),
                distribution: sim.distribution && sim.distribution.length > 0 ? sim.distribution : [3, 8, 16, 29, 48, 73, 100, 88, 64, 39, 20, 8],
                alerts: (sim.alerts ?? []).map((a, idx) => ({
                  id: `al-real-${idx}`,
                  type: a.type,
                  severity: a.severity,
                  title: a.type === "P85_EXCEEDS_TARGET" ? "P85 excede a meta contratual" : "Índice de criticidade elevado",
                  description: a.message,
                  ...(a.task_id ? { taskId: a.task_id } : {}),
                })),
              },
            }),
          }));
          return;
        } finally {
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
              meanF: cpm * 1.05,
              mcseMean: 0.012,
              p50: cpm * 1.04,
              p85: cpm * 1.16,
              p95: cpm * 1.25,
              isStale: false,
              simulatedStateVersion: item.stateVersion,
              simulatedAt: new Date().toISOString(),
              distribution: [3, 8, 16, 29, 48, 73, 100, 88, 64, 39, 20, 8],
              alerts: cpm * 1.16 > item.targetDays ? [{
                id: crypto.randomUUID(),
                type: "P85_EXCEEDS_TARGET",
                severity: "critical",
                title: "Margem tática acima da meta contratual",
                description: `P85 estimado em ${(cpm * 1.16).toFixed(2)} d.u., acima da meta de ${item.targetDays.toFixed(2)} d.u.`,
              }] : [],
            };
          }
          return { ...item, scenario };
        }),
      }));
      setRunningSimulationId(null);
    },
    approveProposal: (proposalId, confirmed, justification) => {
      const proposal = state.proposals.find((item) => item.id === proposalId);
      const project = proposal ? state.projects.find((item) => item.id === proposal.projectId) : null;
      if (!proposal || !project || !session) throw new ApiError(404, "Proposta não encontrada.");
      requirePermission("APPROVE_PROPOSALS", project.id);
      const effectiveRole = project.userRole;
      if (!effectiveRole) throw new ApiError(403, "Esta ação exige um papel com permissão para essa operação.");
      const reason = approvalBlockReason(
        proposal,
        project.stateVersion,
        project.scenario?.p85 ?? 0,
        effectiveRole,
        confirmed,
        justification,
      );
      if (reason) throw new ApiError(400, reason);
      if (!isMockMode) {
        void apiRequest(`/api/v1/projects/${project.id}/proposals/${proposalId}/decide`, {
          method: "POST",
          body: JSON.stringify({ decision: "APPROVED", justification }),
        }).catch(() => {});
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
          tasks: current.tasks.map((task) => {
            if (proposal.id === "prop-shift-t2" && task.id === "task-t2") {
              return { ...task, mostLikely: 7.25, pessimistic: 13.05 };
            }
            if (proposal.id === "prop-risk-r1" && task.id === "task-t3") {
              return { ...task, risks: task.risks.map((risk) => risk.id === "R1" ? { ...risk, probability: 0.1, impact: 0.8, status: "MITIGATED" } : risk) };
            }
            return task;
          }),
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
    rejectProposal: (proposalId) => {
      const proposal = state.proposals.find((item) => item.id === proposalId);
      if (!proposal || !session) throw new ApiError(404, "Proposta não encontrada.");
      requirePermission("APPROVE_PROPOSALS", proposal.projectId);
      if (proposal.status === "APPROVED" || proposal.status === "REJECTED") {
        throw new ApiError(400, "Esta proposta já foi decidida.");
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
    promoteDraft: (draftId) => {
      const draft = state.draftRisks.find((item) => item.id === draftId);
      if (!draft || draft.status !== "ACTIVE") throw new ApiError(404, "Rascunho ativo não encontrado.");
      requirePermission("PROMOTE_RISKS", draft.projectId);
      const project = state.projects.find((item) => item.id === draft.projectId);
      if (!project) throw new ApiError(404, "Projeto não encontrado.");
      if (isDraftExpired(draft.createdStateVersion, project.stateVersion, draft.expiresAt)) throw new ApiError(400, "Este rascunho expirou e não pode ser promovido.");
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
          impact: { p50: 0.08, p85: 0.21, p95: 0.34, mean: 0.13, criticality: [] },
          rationale: draft.descriptionPlain,
        }, ...current.proposals],
      }));
    },
    discardDraft: (draftId) => {
      const draft = state.draftRisks.find((item) => item.id === draftId);
      if (!draft) throw new ApiError(404, "Rascunho não encontrado.");
      requirePermission("PROMOTE_RISKS", draft.projectId);
      setState((current) => ({
        ...current,
        draftRisks: current.draftRisks.map((item) => item.id === draftId ? { ...item, status: "DISCARDED" } : item),
      }));
    },
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [state, session, hydrated, sessionNotice, theme, runningSimulationId]);

  return <DemoContext.Provider value={value}>{children}</DemoContext.Provider>;
}

export function useDemo(): DemoContextValue {
  const context = useContext(DemoContext);
  if (!context) throw new Error("useDemo deve ser usado dentro de DemoProvider.");
  return context;
}
