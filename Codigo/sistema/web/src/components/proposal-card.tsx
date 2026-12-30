import { useId, useState } from "react";
import { Bot, Check, ChevronRight, CircleAlert, Clock3, LockKeyhole, ShieldAlert, X } from "lucide-react";
import { toast } from "sonner";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { ProposalStatusBadge, showError } from "@/components/common";
import { useDemo } from "@/lib/demo-store";
import { approvalBlockReason, requiresDoubleConfirmation } from "@/lib/governance";
import { actionLabels, formatDateTime, formatDelta } from "@/lib/format";
import type { Project, Proposal, Task } from "@/lib/demo-types";
import { cn } from "@/lib/utils";

function renderDecisionHint(manager: boolean, blockReason: string | null) {
  if (!manager) {
    return <span className="flex items-center gap-1.5"><LockKeyhole className="h-3.5 w-3.5" />Somente MANAGER pode decidir esta proposta.</span>;
  }
  if (blockReason) return <span>{blockReason}</span>;
  return <span className="flex items-center gap-1.5 text-success"><Check className="h-3.5 w-3.5" />Travas de segurança verificadas.</span>;
}

function deltaToneClass(value: number, inverse: boolean): string {
  if (value === 0) return "bg-secondary text-muted-foreground";
  const favorable = inverse ? value > 0 : value < 0;
  return favorable ? "bg-success-soft text-success" : "bg-danger-soft text-destructive";
}

function Delta({ value, suffix = " d.u.", inverse = false }: { value: number; suffix?: string; inverse?: boolean }) {
  return (
    <span className={cn("inline-flex rounded-md px-2 py-1 font-mono text-xs font-semibold tabular-nums", deltaToneClass(value, inverse))}>
      {formatDelta(value, suffix)}
    </span>
  );
}

/**
 * Renderiza o cartão de aprovação Categoria 2 com diff estruturado, deltas CRN e racional isolado em texto puro.
 */
export function ProposalCard({ proposal, project, tasks }: { proposal: Proposal; project: Project; tasks: Task[] }) {
  const { approveProposal, rejectProposal, loadProjectDetails, refreshProjects } = useDemo();
  const [confirmed, setConfirmed] = useState(false);
  const [justification, setJustification] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const id = useId();
  const role = project.userRole ?? "AUDITOR";
  const isStale = proposal.status === "STALE" || proposal.baseStateVersion < project.stateVersion;
  const needsDoubleConfirmation = Boolean(proposal.requiresDoubleConfirm) || requiresDoubleConfirmation(proposal, project.scenario?.p85 ?? 0);
  const blockReason = approvalBlockReason(proposal, project.stateVersion, project.scenario?.p85 ?? 0, role, confirmed, justification);
  const actionable = proposal.status === "PENDING_APPROVAL" || proposal.status === "STALE";
  const manager = role === "MANAGER";

  const approve = async () => {
    setSubmitting(true);
    try {
      await approveProposal(proposal.id, confirmed, justification);
      toast.success("Alteração aprovada. A linha de base avançou e o cenário foi marcado para nova simulação.");
    } catch (error) {
      await Promise.all([refreshProjects(), loadProjectDetails(project.id)]).catch(() => {});
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  const reject = async () => {
    setSubmitting(true);
    try {
      await rejectProposal(proposal.id);
      toast.success("Proposta rejeitada. Nenhum parâmetro do projeto foi alterado.");
    } catch (error) {
      await loadProjectDetails(project.id).catch(() => {});
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <article className="overflow-hidden rounded-xl border bg-card shadow-xs">
      <header className="border-b p-5">
        <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
          <div className="min-w-0">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <Badge variant="outline" className="border-primary/25 bg-accent font-mono text-[9px] uppercase tracking-[0.07em] text-accent-foreground">
                {actionLabels[proposal.actionType]}
              </Badge>
              <ProposalStatusBadge status={proposal.status} />
              {proposal.warning && <Badge variant="outline" className="border-destructive/25 bg-danger-soft text-[9px] text-destructive">REVISÃO OBRIGATÓRIA</Badge>}
            </div>
            <h2 className="text-base font-semibold tracking-[-0.02em]">{proposal.summary}</h2>
            <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 font-mono text-[10px] text-muted-foreground">
              <span>ID {proposal.id}</span>
              <span>Gatilho: {proposal.trigger}</span>
              <span>{formatDateTime(proposal.createdAt)}</span>
            </div>
          </div>
          <div className="shrink-0 rounded-lg border bg-secondary/50 px-3 py-2 text-right">
            <div className="text-[9px] uppercase tracking-wider text-muted-foreground">Estado de origem</div>
            <div className="mt-1 font-mono text-xs font-semibold">base_state_version: v{proposal.baseStateVersion}</div>
          </div>
        </div>
      </header>

      {(proposal.warning || isStale) && (
        <div className="space-y-2 border-b p-4 pb-0">
          {proposal.warning && (
            <div className="flex gap-3 rounded-lg border border-destructive/30 bg-danger-soft p-3 text-destructive" role="alert">
              <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
              <div>
                <div className="text-xs font-semibold">Deslocamento de estimativa sem evidência empírica</div>
                <p className="mt-1 text-xs leading-5 opacity-90">A variação supera 30% e exige dupla confirmação e justificativa do gestor antes da aprovação.</p>
              </div>
            </div>
          )}
          {isStale && (
            <div className="mb-4 flex gap-3 rounded-lg border border-warning/30 bg-warning-soft p-3 text-warning" role="alert">
              <Clock3 className="mt-0.5 h-4 w-4 shrink-0" />
              <div>
                <div className="text-xs font-semibold">Proposta desatualizada</div>
                <p className="mt-1 text-xs leading-5">Estado do projeto avançou — reexecute a simulação what-if antes de aprovar.</p>
              </div>
            </div>
          )}
        </div>
      )}

      <div className="grid xl:grid-cols-[1.2fr_0.8fr]">
        <section className="p-5 xl:border-r">
          <div className="mb-3 flex items-center justify-between gap-3">
            <h3 className="text-xs font-semibold uppercase tracking-[0.08em]">Diff estruturado</h3>
            <span className="font-mono text-[9px] uppercase tracking-wider text-muted-foreground">Determinístico</span>
          </div>
          <div className="overflow-x-auto rounded-lg border">
            <table className="w-full min-w-[480px] border-collapse text-left">
              <thead className="bg-secondary/60 text-[10px] uppercase tracking-wider text-muted-foreground">
                <tr><th className="px-3 py-2 font-medium">Alvo</th><th className="px-3 py-2 font-medium">Parâmetro</th><th className="px-3 py-2 font-medium">Antes</th><th className="px-3 py-2 font-medium">Depois</th></tr>
              </thead>
              <tbody className="divide-y text-xs">
                {proposal.diff.map((row, index) => (
                  <tr key={`${row.target}-${row.parameter}-${index}`}>
                    <td className="px-3 py-3 font-medium">{row.target}</td>
                    <td className="px-3 py-3 text-muted-foreground">{row.parameter}</td>
                    <td className="px-3 py-3 font-mono text-muted-foreground line-through decoration-muted-foreground/40">{row.before}</td>
                    <td className="px-3 py-3 font-mono font-semibold text-foreground">{row.after}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>

        <section className="border-t p-5 xl:border-t-0">
          <div className="mb-3 flex items-center justify-between gap-3">
            <h3 className="text-xs font-semibold uppercase tracking-[0.08em]">Impacto simulado via CRN</h3>
            <span className="font-mono text-[9px] uppercase tracking-wider text-muted-foreground">Motor</span>
          </div>
          <div className="grid grid-cols-2 gap-2">
            {([
              ["Δ P50", proposal.impact.p50],
              ["Δ P85", proposal.impact.p85],
              ["Δ P95", proposal.impact.p95],
              ["Δ F̄", proposal.impact.mean],
            ] as Array<[string, number]>).map(([label, value]) => (
              <div key={label} className="rounded-lg border bg-secondary/35 p-3">
                <div className="mb-2 text-[10px] text-muted-foreground">{label}</div>
                <Delta value={value} />
              </div>
            ))}
          </div>
          {proposal.impact.criticality.length > 0 && (
            <div className="mt-3 space-y-2 rounded-lg border p-3">
              <div className="text-[10px] font-medium text-muted-foreground">Índice de criticidade por tarefa</div>
              {proposal.impact.criticality.map((impact) => {
                const task = tasks.find((item) => item.id === impact.taskId);
                return (
                  <div key={impact.taskId} className="flex items-center justify-between gap-3 text-xs">
                    <span className="truncate">{task?.externalKey ?? impact.taskId} · {task?.titleSanitized ?? "Tarefa afetada"}</span>
                    <Delta value={impact.delta * 100} suffix=" p.p." />
                  </div>
                );
              })}
            </div>
          )}
          <p className="mt-3 text-[10px] leading-4 text-muted-foreground">Mesmas sementes aleatórias nos cenários base e proposto. Impacto calculado sem LLM.</p>
        </section>
      </div>

      {actionable && needsDoubleConfirmation && (
        <div className="border-t bg-danger-soft/35 p-5">
          <div className="flex items-start gap-3">
            <Checkbox id={`${id}-confirm`} checked={confirmed} onCheckedChange={(value) => setConfirmed(value === true)} disabled={!manager || isStale || submitting} />
            <div className="min-w-0 flex-1">
              <Label htmlFor={`${id}-confirm`} className="cursor-pointer text-xs font-semibold leading-5">Dupla confirmação: revisei o diff e aceito alterar a linha de base.</Label>
              <div className="mt-3">
                <Label htmlFor={`${id}-justification`} className="text-[11px] text-muted-foreground">Justificativa obrigatória do gerente</Label>
                <Textarea id={`${id}-justification`} value={justification} onChange={(event) => setJustification(event.target.value)} disabled={!manager || isStale || submitting} placeholder="Registre a evidência e o motivo desta decisão (mínimo de 10 caracteres)." className="mt-2 min-h-20 bg-card text-base sm:text-sm" />
              </div>
            </div>
          </div>
        </div>
      )}

      <Accordion type="single" collapsible className="border-t px-5">
        <AccordionItem value="ai-rationale" className="border-b-0">
          <AccordionTrigger className="py-3.5 text-xs font-medium text-muted-foreground hover:no-underline">
            <span className="flex items-center gap-2"><Bot className="h-4 w-4" />Justificativa da IA (texto não verificado — recolhido por padrão)</span>
          </AccordionTrigger>
          <AccordionContent>
            <div className="rounded-lg border border-warning/20 bg-warning-soft/45 p-4">
              <div className="mb-2 flex items-center gap-2 text-[10px] font-semibold uppercase tracking-wider text-warning"><CircleAlert className="h-3.5 w-3.5" />Conteúdo gerado por IA · não verificado</div>
              <p className="whitespace-pre-wrap break-words font-mono text-[11px] leading-5 text-muted-foreground">{proposal.rationale}</p>
            </div>
          </AccordionContent>
        </AccordionItem>
      </Accordion>

      {actionable && (
        <footer className="flex flex-col gap-3 border-t bg-secondary/25 p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="text-[11px] text-muted-foreground">
            {renderDecisionHint(manager, blockReason)}
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" className="min-h-[44px] sm:min-h-0" onClick={() => void reject()} disabled={!manager || submitting || proposal.status === "APPROVED" || proposal.status === "REJECTED"}><X />Rejeitar proposta</Button>
            <Button size="sm" className="min-h-[44px] sm:min-h-0" onClick={() => void approve()} disabled={submitting || blockReason !== null} title={blockReason ?? "Aprovar alteração"}>Aprovar alteração na linha de base<ChevronRight /></Button>
          </div>
        </footer>
      )}
    </article>
  );
}
