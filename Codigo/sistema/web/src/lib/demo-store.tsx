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
    description: "Projeto conectado ao Core PM (PostgreSQL 16).",
    repository: "Não conectado",
    targetDays: Number.isFinite(p.target_days) ? p.target_days : 0,
    stateVersion: p.state_version ?? 1,
    baselineVersion: p.baseline_version ?? 1,
    cRev: Number.isFinite(p.c_rev) ? p.c_rev : 0.8,
    lambda: Number.isFinite(p.lambda) ? p.lambda : 4,
    lastSyncAt: "",
    syncStatus: "SYNCED",
    scenario: null,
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
  applyGitHubConnectedUser: (user: { name: string; github_username?: string; github_connected?: boolean }) => void;
  refreshProjects: () => Promise<void>;
  updateProfile: (input: { name: string; githubUsername?: string | undefined; avatarDataUrl?: string | undefined; currentPassword?: string | undefined; newPassword?: string | undefined }) => Promise<void>;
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
    void apiRequest<ApiProject[]>("/api/v1/projects", { signal: controller.signal })
      .then((apiProjects) => {
        if (cancelled) return;
        const mapped = Array.isArray(apiProjects) ? apiProjects.map(mapApiProjectToProject) : [];
        setState({ ...createEmptyState(), projects: mapped });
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

  const requirePermission = (permission: Permission) => {
    if (!session || !can(session.role, permission)) {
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
    updateProfile: async (input) => {
      if (!session) throw new ApiError(401, "Sessão não encontrada.");
      if (!isMockMode) {
        const res = await apiRequest<{ id: string; name: string; email: string; role: Role; avatar_data_url?: string; github_username?: string }>("/api/v1/users/me", {
          method: "PATCH",
          body: JSON.stringify({
            name: input.name,
            github_username: input.githubUsername ?? "",
            avatar_data_url: input.avatarDataUrl,
            current_password: input.currentPassword ?? "",
            new_password: input.newPassword ?? "",
          }),
        });
        const next: Session = {
          ...session, name: res.name, avatarDataUrl: res.avatar_data_url, githubUsername: res.github_username,
        };
        const { avatarDataUrl: _omit, ...light } = next;
        window.localStorage.setItem("tatica.session", JSON.stringify(light));
        setSession(next);
        return;
      }
      const next: Session = { ...session, name: input.name, avatarDataUrl: input.avatarDataUrl, githubUsername: input.githubUsername };
      const { avatarDataUrl: _omit, ...light } = next;
      window.localStorage.setItem("tatica.session", JSON.stringify(light));
      setSession(next);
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
      requirePermission("EDIT_TASKS");
      if (!input.title.trim() || input.title.trim().length > 120) {
        throw new ApiError(400, "O título deve ter entre 1 e 120 caracteres.");
      }
      const pertError = validatePert(input.optimistic, input.mostLikely, input.pessimistic);
      if (pertError) throw new ApiError(400, pertError);
      setState((current) => ({
        ...current,
        projects: current.projects.map((project) => project.id === input.projectId ? touchProject(project) : project),
        tasks: [...current.tasks.filter((task) => task.id !== taskId), {
          id: taskId ?? crypto.randomUUID(),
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
      requirePermission("MANAGE_DEPENDENCIES");
      if (!state.tasks.some((task) => task.id === predecessorId && task.projectId === projectId) || !state.tasks.some((task) => task.id === successorId && task.projectId === projectId)) throw new ApiError(400, "As tarefas devem pertencer ao mesmo projeto.");
      const projectDependencies = state.dependencies.filter((dependency) => dependency.projectId === projectId);
      if (wouldCreateCycle(projectDependencies, predecessorId, successorId)) {
        throw new ApiError(400, "Dependência rejeitada: a relação criaria um ciclo no DAG ou já existe.");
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
      requirePermission("APPROVE_PROPOSALS");
      const proposal = state.proposals.find((item) => item.id === proposalId);
      const project = proposal ? state.projects.find((item) => item.id === proposal.projectId) : null;
      if (!proposal || !project || !session) throw new ApiError(404, "Proposta não encontrada.");
      const reason = approvalBlockReason(
        proposal,
        project.stateVersion,
        project.scenario?.p85 ?? 0,
        session.role,
        confirmed,
        justification,
      );
      if (reason) throw new ApiError(400, reason);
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
      requirePermission("APPROVE_PROPOSALS");
      const proposal = state.proposals.find((item) => item.id === proposalId);
      if (!proposal || !session) throw new ApiError(404, "Proposta não encontrada.");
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
      requirePermission("PROMOTE_RISKS");
      const draft = state.draftRisks.find((item) => item.id === draftId);
      if (!draft || draft.status !== "ACTIVE") throw new ApiError(404, "Rascunho ativo não encontrado.");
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
      requirePermission("PROMOTE_RISKS");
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
