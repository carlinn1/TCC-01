import type { ReactNode } from "react";
import { Check, Copy, Inbox, LockKeyhole } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { formatNumber, proposalStatusLabels, roleLabels, taskStatusLabels } from "@/lib/format";
import type { ProposalStatus, Role, TaskStatus } from "@/lib/demo-types";

export function PageHeader({ eyebrow, title, description, actions }: {
  eyebrow?: string;
  title: string;
  description?: string;
  actions?: ReactNode;
}) {
  return (
    <div className="mb-6 flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
      <div className="min-w-0">
        {eyebrow && <div className="mb-2 text-[11px] font-semibold uppercase tracking-[0.16em] text-primary">{eyebrow}</div>}
        <h1 className="text-2xl font-semibold tracking-[-0.035em] text-foreground sm:text-[28px]">{title}</h1>
        {description && <p className="mt-2 max-w-3xl text-sm leading-6 text-muted-foreground">{description}</p>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

export function RoleBadge({ role, className }: { role: Role; className?: string }) {
  return (
    <Badge variant="outline" className={cn(
      "gap-1.5 rounded-full px-2 py-0.5 font-mono text-[9px] tracking-[0.08em]",
      role === "MANAGER" && "border-primary/30 bg-accent text-accent-foreground",
      role === "DEVELOPER" && "border-info/30 bg-secondary text-info",
      role === "AUDITOR" && "border-warning/30 bg-warning-soft text-warning",
      className,
    )}>
      <span className="h-1.5 w-1.5 rounded-full bg-current" />
      {role === "MANAGER" ? roleLabels.MANAGER : role === "DEVELOPER" ? roleLabels.DEVELOPER : roleLabels.AUDITOR}
    </Badge>
  );
}

export function TaskStatusBadge({ status }: { status: TaskStatus }) {
  return (
    <Badge variant="outline" className={cn(
      "whitespace-nowrap rounded-full border-transparent px-2 py-0.5 text-[10px] font-medium",
      status === "DONE" && "bg-success-soft text-success",
      status === "IN_PROGRESS" && "bg-accent text-accent-foreground",
      status === "IN_REVIEW" && "bg-warning-soft text-warning",
      (status === "TODO" || status === "CANCELLED") && "bg-secondary text-muted-foreground",
    )}>
      {taskStatusLabels[status]}
    </Badge>
  );
}

export function ProposalStatusBadge({ status }: { status: ProposalStatus }) {
  return (
    <Badge variant="outline" className={cn(
      "rounded-full border-transparent px-2 py-0.5 text-[10px] font-medium",
      status === "PENDING_APPROVAL" && "bg-warning-soft text-warning",
      status === "APPROVED" && "bg-success-soft text-success",
      status === "REJECTED" && "bg-danger-soft text-destructive",
      (status === "STALE" || status === "EXPIRED") && "bg-secondary text-muted-foreground",
    )}>
      {proposalStatusLabels[status]}
    </Badge>
  );
}

export function ProgressBar({ value, tone = "primary", label }: {
  value: number;
  tone?: "primary" | "warning" | "critical";
  label?: string;
}) {
  const safeValue = Math.min(100, Math.max(0, value));
  const color = tone === "critical" ? "var(--destructive)" : tone === "warning" ? "var(--warning)" : "var(--primary)";
  return (
    <div className="flex items-center gap-2">
      <svg className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full" viewBox="0 0 100 6" preserveAspectRatio="none" role="progressbar" aria-valuenow={safeValue} aria-valuemin={0} aria-valuemax={100} aria-label={label ?? `Progresso: ${safeValue}%`}>
        <rect width="100" height="6" rx="3" fill="var(--muted)" />
        <rect width={safeValue} height="6" rx="3" fill={color} />
      </svg>
      <span className="font-mono text-[11px] tabular-nums text-muted-foreground">{formatNumber(safeValue, value % 1 === 0 ? 0 : 1)}%</span>
    </div>
  );
}

export function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
      toast.success(`${label} copiado.`);
    } catch {
      toast.error("Não foi possível copiar automaticamente.");
    }
  };
  return (
    <Button type="button" variant="ghost" size="icon-xs" onClick={copy} aria-label={`Copiar ${label}`} title={`Copiar ${label}`}>
      {copied ? <Check className="text-success" /> : <Copy />}
    </Button>
  );
}

export function EmptyState({ icon, title, description, action }: {
  icon?: ReactNode;
  title: string;
  description: string;
  action?: ReactNode;
}) {
  return (
    <div className="flex min-h-56 flex-col items-center justify-center rounded-xl border border-dashed bg-card px-6 py-10 text-center">
      <div className="mb-4 grid h-11 w-11 place-items-center rounded-xl bg-secondary text-muted-foreground">{icon ?? <Inbox className="h-5 w-5" />}</div>
      <h3 className="text-sm font-semibold">{title}</h3>
      <p className="mt-2 max-w-sm text-sm leading-6 text-muted-foreground">{description}</p>
      {action && <div className="mt-5">{action}</div>}
    </div>
  );
}

export function PermissionHint({ children }: { children: ReactNode }) {
  return <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"><LockKeyhole className="h-3.5 w-3.5" />{children}</span>;
}

export function showError(error: unknown) {
  toast.error(error instanceof Error ? error.message : "Não foi possível concluir a operação.");
}
