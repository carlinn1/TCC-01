import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ClipboardCheck, LockKeyhole, ShieldCheck } from "lucide-react";
import { z } from "zod";
import { EmptyState, PageHeader } from "@/components/common";
import { ProposalCard } from "@/components/proposal-card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useDemo } from "@/lib/demo-store";
import { proposalStatusLabels } from "@/lib/format";
import type { ProposalStatus } from "@/lib/demo-types";

export const Route = createFileRoute("/projects/$projectId/approvals")({
  validateSearch: z.object({ status: z.string().optional() }),
  head: () => ({ meta: [
    { title: "Aprovações governadas · Tática" }, { name: "description", content: "Fila fail-closed de propostas da IA com diff, impacto CRN e aprovação humana." },
    { property: "og:title", content: "Aprovações governadas · Tática" }, { property: "og:description", content: "Revise o impacto determinístico antes de decidir propostas da IA." },
    { property: "og:type", content: "website" }, { name: "twitter:card", content: "summary_large_image" },
  ] }), component: ApprovalsPage,
});
const statuses: ProposalStatus[] = ["PENDING_APPROVAL", "APPROVED", "REJECTED", "STALE", "EXPIRED"];
function ApprovalsPage() {
  const { projectId } = Route.useParams(); const search = Route.useSearch(); const navigate = useNavigate({ from: Route.fullPath });
  const { state } = useDemo(); const project = state.projects.find((item) => item.id === projectId);
  const tasks = state.tasks.filter((task) => task.projectId === projectId); const proposals = state.proposals.filter((proposal) => proposal.projectId === projectId);
  const selectedStatus = statuses.includes(search.status as ProposalStatus) ? search.status as ProposalStatus : "ALL";
  const filtered = selectedStatus === "ALL" ? proposals : proposals.filter((proposal) => proposal.status === selectedStatus);
  if (!project) return null; const pending = proposals.filter((proposal) => proposal.status === "PENDING_APPROVAL").length;
  const projectRole = project.userRole;
  const roleLoading = projectRole === undefined;
  return <><PageHeader eyebrow="RF09 / RF11 · Categoria 2" title="Fila de aprovação governada" description="Toda alteração na linha de base exige uma decisão humana explícita. O diff e o impacto do motor precedem qualquer texto gerado pela IA." actions={<Select value={selectedStatus} onValueChange={(value) => navigate({ to: ".", search: value === "ALL" ? {} : { status: value } })}><SelectTrigger className="w-full min-w-0 bg-card text-base sm:w-52 sm:text-sm"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="ALL">Todos os status · {proposals.length}</SelectItem>{statuses.map((status) => <SelectItem key={status} value={status}>{proposalStatusLabels[status]} · {proposals.filter((proposal) => proposal.status === status).length}</SelectItem>)}</SelectContent></Select>} />
    <div className="mb-5 flex flex-col gap-3 rounded-xl border border-primary/20 bg-accent/40 p-4 sm:flex-row sm:items-center"><div className="grid h-9 w-9 shrink-0 place-items-center rounded-lg bg-primary text-primary-foreground"><ShieldCheck className="h-4 w-4" /></div><div className="flex-1"><div className="text-xs font-semibold text-accent-foreground">Política fail-closed ativa</div><p className="mt-1 text-[11px] leading-5 text-muted-foreground">Se a versão do estado avançar, a proposta fica obsoleta e a aprovação é bloqueada automaticamente.</p></div><div className="rounded-lg border bg-card px-3 py-2 text-center"><div className="font-mono text-lg font-semibold">{pending}</div><div className="text-[9px] uppercase tracking-wider text-muted-foreground">Pendentes</div></div></div>
    {roleLoading ? (
      <div className="mb-5 flex items-center gap-2 rounded-lg border bg-secondary/60 px-4 py-3 text-xs text-muted-foreground">Carregando permissões do projeto…</div>
    ) : projectRole !== "MANAGER" && (
      <div className="mb-5 flex items-center gap-2 rounded-lg border bg-secondary/60 px-4 py-3 text-xs text-muted-foreground"><LockKeyhole className="h-4 w-4" />Modo consulta: seu perfil neste projeto ({projectRole}) pode revisar os dados, mas apenas MANAGER aprova ou rejeita propostas.</div>
    )}
    <div className="space-y-5">{filtered.map((proposal) => <ProposalCard key={proposal.id} proposal={proposal} project={project} tasks={tasks} />)}</div>
    {filtered.length === 0 && <EmptyState icon={<ClipboardCheck className="h-5 w-5" />} title="Nenhuma proposta neste filtro" description="Altere o status selecionado para consultar outras decisões da trilha governada." />}</>;
}
