export const formatNumber = (value: number, digits = 2) => new Intl.NumberFormat("pt-BR", {
  minimumFractionDigits: digits,
  maximumFractionDigits: digits,
}).format(value);

export const formatDateTime = (value: string) => {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return "Agora";
  return new Intl.DateTimeFormat("pt-BR", {
    day: "2-digit",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    timeZone: "UTC",
  }).format(date).replace(".", "") + " UTC";
};

export const formatDate = (value: string) => {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return "—";
  return new Intl.DateTimeFormat("pt-BR", {
    day: "2-digit",
    month: "short",
    year: "numeric",
    timeZone: "UTC",
  }).format(date).replaceAll(".", "");
};

export const formatDelta = (value: number, suffix = " d.u.") => `${value > 0 ? "+" : value < 0 ? "−" : ""}${formatNumber(Math.abs(value))}${suffix}`;

export const roleLabels = {
  MANAGER: "Gestor",
  DEVELOPER: "Desenvolvedor",
  AUDITOR: "Auditor",
} as const;

export const actionLabels = {
  UPDATE_TASK_ESTIMATES: "Atualizar estimativas",
  MODIFY_DEPENDENCY_GRAPH: "Modificar grafo de dependências",
  ACTIVATE_OR_MITIGATE_RISK: "Ativar ou mitigar risco",
  UPDATE_PROJECT_BASELINE: "Atualizar linha de base",
} as const;

export const proposalStatusLabels = {
  PENDING_APPROVAL: "Pendente",
  APPROVED: "Aprovada",
  REJECTED: "Rejeitada",
  STALE: "Desatualizada",
  EXPIRED: "Expirada",
} as const;

export const taskStatusLabels = {
  TODO: "A fazer",
  IN_PROGRESS: "Em andamento",
  IN_REVIEW: "Em revisão",
  DONE: "Concluída",
  CANCELLED: "Cancelada",
} as const;
