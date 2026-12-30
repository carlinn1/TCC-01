import { useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowRight, Bot, CalendarClock, LockKeyhole, ShieldQuestion, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { EmptyState, PageHeader, showError } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useDemo } from "@/lib/demo-store";
import { formatDate, formatDateTime, formatNumber } from "@/lib/format";
import { can, isDraftExpired } from "@/lib/governance";
import type { DraftRiskStatus } from "@/lib/demo-types";

export const Route = createFileRoute("/projects/$projectId/draft-risks")({
  head: () => ({ meta: [
    { title: "Riscos em quarentena · Tática" }, { name: "description", content: "Rascunhos de risco sugeridos pela IA com peso zero no simulador." },
    { property: "og:title", content: "Riscos em quarentena · Tática" }, { property: "og:description", content: "Revise riscos autônomos antes de promovê-los à aprovação." },
    { property: "og:type", content: "website" }, { name: "twitter:card", content: "summary_large_image" },
  ] }), component: DraftRisksPage,
});

const statusLabels: Record<DraftRiskStatus, string> = {
  DRAFT: "Em quarentena",
  PROMOTED: "Promovidos (Cat. 2)",
  EXPIRED: "Expirados",
  REJECTED: "Rejeitados",
};

const statuses: DraftRiskStatus[] = ["DRAFT", "PROMOTED", "EXPIRED", "REJECTED"];

function DraftRisksPage() {
  const { projectId } = Route.useParams();
  const navigate = useNavigate();
  const { state, promoteDraft, discardDraft, loadProjectDetails } = useDemo();
  const [filter, setFilter] = useState<"ALL" | DraftRiskStatus>("DRAFT");
  const [busyId, setBusyId] = useState<string | null>(null);

  const project = state.projects.find((item) => item.id === projectId);
  if (!project) return null;

  const projectDrafts = state.draftRisks.filter((draft) => draft.projectId === projectId);
  const activeCount = projectDrafts.filter(
    (draft) => draft.status === "DRAFT" && draft.createdStateVersion === project.stateVersion,
  ).length;
  const visible = filter === "ALL" ? projectDrafts : projectDrafts.filter((draft) => draft.status === filter);
  const projectRole = project.userRole;
  const roleLoading = projectRole === undefined;
  const manager = !roleLoading && can(projectRole, "PROMOTE_RISKS");

  const promote = async (id: string) => {
    setBusyId(id);
    try {
      await promoteDraft(id);
      toast.success("Rascunho promovido à fila Categoria 2 com simulação CRN. O simulador permanece inalterado.", {
        action: { label: "Ver aprovações", onClick: () => void navigate({ to: "/projects/$projectId/approvals", params: { projectId } }) },
      });
    } catch (error) {
      await loadProjectDetails(projectId).catch(() => {});
      showError(error);
    } finally {
      setBusyId(null);
    }
  };

  const discard = async (id: string) => {
    setBusyId(id);
    try {
      await discardDraft(id);
      toast.success("Rascunho rejeitado sem afetar o simulador.");
    } catch (error) {
      await loadProjectDetails(projectId).catch(() => {});
      showError(error);
    } finally {
      setBusyId(null);
    }
  };

  return (
    <>
      <PageHeader
        eyebrow="Categoria 1 · Autonomia restrita"
        title="Quarentena de rascunhos da IA"
        description="Sugestões autônomas ficam isoladas do modelo probabilístico até que um gestor as promova à fila de aprovação."
        actions={
          <Select value={filter} onValueChange={(v) => setFilter(v as "ALL" | DraftRiskStatus)}>
            <SelectTrigger className="w-full min-w-0 bg-card text-base sm:w-52 sm:text-sm"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="ALL">Todos · {projectDrafts.length}</SelectItem>
              {statuses.map((st) => (
                <SelectItem key={st} value={st}>{statusLabels[st]} · {projectDrafts.filter((d) => d.status === st).length}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        }
      />
      <div className="mb-5 grid gap-4 rounded-xl border border-warning/30 bg-warning-soft p-5 sm:grid-cols-[1fr_auto] sm:items-center">
        <div className="flex gap-3">
          <ShieldQuestion className="h-6 w-6 shrink-0 text-warning" />
          <div className="min-w-0">
            <Badge variant="outline" className="border-warning/30 bg-card text-warning">Em quarentena — peso zero no simulador</Badge>
            <p className="mt-2 max-w-3xl text-xs leading-5 text-muted-foreground">Nenhum rascunho altera durações, riscos ativos ou distribuições. Expira após 7 dias ou quando a diferença de versões supera 5.</p>
          </div>
        </div>
        <div className="rounded-lg border bg-card px-4 py-3 text-center">
          <div className="font-mono text-xl font-semibold">{activeCount}<span className="text-sm text-muted-foreground"> / 3</span></div>
          <div className="text-[9px] uppercase tracking-wider text-muted-foreground">Cota nesta versão</div>
        </div>
      </div>
      {roleLoading ? (
        <div className="mb-5 flex items-center gap-2 rounded-lg border bg-secondary/60 px-4 py-3 text-xs text-muted-foreground">Carregando permissões do projeto…</div>
      ) : !manager && (
        <div className="mb-5 flex items-center gap-2 rounded-lg border bg-secondary/60 px-4 py-3 text-xs text-muted-foreground"><LockKeyhole className="h-4 w-4 shrink-0" />Somente MANAGER promove ou rejeita rascunhos.</div>
      )}
      {visible.length ? (
        <div className="grid gap-4 xl:grid-cols-2">
          {visible.map((draft) => {
            const versionDelta = project.stateVersion - draft.createdStateVersion;
            const expired = draft.status === "EXPIRED" || isDraftExpired(draft.createdStateVersion, project.stateVersion, draft.expiresAt);
            const actionable = draft.status === "DRAFT";
            const busy = busyId === draft.id;
            return (
              <article key={draft.id} className="flex min-w-0 flex-col rounded-xl border bg-card p-4 shadow-xs sm:p-5">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="grid h-9 w-9 shrink-0 place-items-center rounded-lg bg-secondary text-muted-foreground"><Bot className="h-4 w-4" /></div>
                  <div className="min-w-0 flex-1">
                    <div className="mb-1 break-all font-mono text-[9px] uppercase tracking-wider text-muted-foreground">{draft.id} · sugestão não verificada</div>
                    <h2 className="break-words text-sm font-semibold leading-6">{draft.title}</h2>
                  </div>
                  <Badge variant="outline" className="shrink-0 border-warning/25 bg-warning-soft text-[9px] text-warning">{expired ? "EXPIRED" : draft.status}</Badge>
                </div>
                <p className="mt-4 flex-1 whitespace-pre-wrap break-words text-xs leading-6 text-muted-foreground">{draft.descriptionPlain}</p>
                <div className="mt-4 grid grid-cols-2 gap-3">
                  <div className="rounded-lg bg-secondary/55 p-3">
                    <div className="text-[9px] uppercase tracking-wider text-muted-foreground">Probabilidade sugerida</div>
                    <div className="mt-1 font-mono text-lg font-semibold">{formatNumber(draft.suggestedProbability * 100, 0)}%</div>
                  </div>
                  <div className="rounded-lg bg-secondary/55 p-3">
                    <div className="text-[9px] uppercase tracking-wider text-muted-foreground">Impacto sugerido</div>
                    <div className="mt-1 font-mono text-lg font-semibold">+{formatNumber(draft.suggestedImpact)} <span className="text-[10px] font-normal text-muted-foreground">d.u.</span></div>
                  </div>
                </div>
                <div className="mt-4 space-y-1.5 rounded-lg border p-3 font-mono text-[9px] leading-4 text-muted-foreground break-words">
                  <div>Origem: {draft.source}</div>
                  <div>Criado em state_version v{draft.createdStateVersion} · Δv = {versionDelta}</div>
                  <div className="flex flex-wrap items-center gap-1.5"><CalendarClock className="h-3 w-3 shrink-0" />Expira em {formatDate(draft.expiresAt)} · {formatDateTime(draft.createdAt)}</div>
                </div>
                {actionable && (
                  <div className="mt-4 flex flex-wrap justify-end gap-2 border-t pt-4">
                    <Button variant="ghost" size="sm" className="min-h-[44px] sm:min-h-0" disabled={!manager || busy} onClick={() => void discard(draft.id)}><Trash2 />Rejeitar rascunho</Button>
                    <Button size="sm" className="min-h-[44px] sm:min-h-0" disabled={!manager || expired || busy} onClick={() => void promote(draft.id)}>Promover para aprovação<ArrowRight /></Button>
                  </div>
                )}
              </article>
            );
          })}
        </div>
      ) : (
        <EmptyState icon={<ShieldQuestion className="h-5 w-5" />} title="Nenhum rascunho neste filtro" description="A quarentena está vazia para o status selecionado. Novas hipóteses da IA aparecerão aqui sem peso no simulador." />
      )}
    </>
  );
}
