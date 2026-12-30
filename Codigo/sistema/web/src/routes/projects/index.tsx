import { useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { AlertTriangle, ArrowUpRight, CheckCircle2, Clock3, FolderKanban, LogOut, ShieldCheck, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { AppShell } from "@/components/app-shell";
import { LogoMark } from "@/components/logo";
import { PageHeader, PermissionHint, ProposalStatusBadge, showError } from "@/components/common";
import { NewProjectDialog } from "@/components/project-dialogs";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import { formatNumber } from "@/lib/format";
import { can } from "@/lib/governance";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/projects/")({
  head: () => ({ meta: [
    { title: "Projetos · Tática" }, { name: "description", content: "Portfólio de cronogramas com margem tática P85 e propostas de IA governadas." },
    { property: "og:title", content: "Projetos · Tática" }, { property: "og:description", content: "Acompanhe metas, versões e riscos do portfólio." },
    { property: "og:type", content: "website" }, { name: "twitter:card", content: "summary_large_image" },
  ] }),
  component: ProjectsPage,
});

function ProjectsPage() {
  const { state, session, deleteProject, leaveProject } = useDemo();
  const [projectToDelete, setProjectToDelete] = useState<{ id: string; name: string; action: "delete" | "leave" } | null>(null);
  const [deleting, setDeleting] = useState(false);
  const pending = state.proposals.filter((proposal) => proposal.status === "PENDING_APPROVAL").length;
  const onTarget = state.projects.filter((project) => project.scenario && project.scenario.p85 <= project.targetDays).length;

  const confirmDelete = async () => {
    if (!projectToDelete) return;
    setDeleting(true);
    try {
      if (projectToDelete.action === "leave") {
        await leaveProject(projectToDelete.id);
        toast.success(`Você saiu do projeto "${projectToDelete.name}" apenas no Tática.`);
      } else {
        await deleteProject(projectToDelete.id);
        toast.success(`Projeto "${projectToDelete.name}" excluído do Tática.`);
      }
      setProjectToDelete(null);
    } catch (error) {
      showError(error);
    } finally {
      setDeleting(false);
    }
  };
  return (
    <AppShell>
      <PageHeader eyebrow="Visão do portfólio" title="Projetos" description="Selecione um projeto para analisar sua margem tática, caminho crítico e decisões pendentes." actions={<NewProjectDialog />} />
      <section className="mb-6 grid gap-3 sm:grid-cols-3" aria-label="Resumo do portfólio">
        <div className="rounded-xl border bg-card p-4"><div className="flex items-center justify-between text-xs text-muted-foreground">Projetos ativos<FolderKanban className="h-4 w-4" /></div><div className="mt-3 font-mono text-2xl font-semibold">{state.projects.length}</div><div className="mt-1 text-[11px] text-muted-foreground">com integração GitHub/CI</div></div>
        <div className="rounded-xl border bg-card p-4"><div className="flex items-center justify-between text-xs text-muted-foreground">Dentro da meta P85<CheckCircle2 className="h-4 w-4 text-success" /></div><div className="mt-3 font-mono text-2xl font-semibold">{onTarget}<span className="text-sm text-muted-foreground"> / {state.projects.length}</span></div><div className="mt-1 text-[11px] text-muted-foreground">probabilidade de entrega ≥ 85%</div></div>
        <div className="rounded-xl border bg-card p-4"><div className="flex items-center justify-between text-xs text-muted-foreground">Aguardando gestor<Clock3 className="h-4 w-4 text-warning" /></div><div className="mt-3 font-mono text-2xl font-semibold">{pending}</div><div className="mt-1 text-[11px] text-muted-foreground">propostas Categoria 2</div></div>
      </section>
      {state.projects.length > 0 && !can(session?.role ?? null, "CREATE_PROJECT") && <div className="mb-4 rounded-lg border bg-secondary/50 px-4 py-3"><PermissionHint>Seu perfil pode consultar projetos; apenas MANAGER cria novos projetos.</PermissionHint></div>}
      {state.projects.length === 0 ? (
        <section className="rounded-xl border border-dashed bg-card p-10 text-center" aria-label="Workspace vazio">
          <FolderKanban className="mx-auto h-10 w-10 text-primary/70" />
          <h2 className="mt-4 text-lg font-semibold tracking-[-0.02em]">Sua conta está zerada</h2>
          <p className="mx-auto mt-2 max-w-md text-xs leading-5 text-muted-foreground">
            Conecte sua conta GitHub no perfil para importar repositórios reais e derivar automaticamente seu papel (Gestor, Desenvolvedor ou Auditor) em cada projeto.
          </p>
          <div className="mt-6 flex items-center justify-center gap-3">
            <Link to="/profile" className="inline-flex h-9 items-center gap-2 rounded-lg bg-primary px-4 text-xs font-medium text-primary-foreground hover:bg-primary/90">
              {session?.githubConnected ? "Escolher repositório GitHub no Perfil" : "Conectar GitHub no Perfil"}
              <ArrowUpRight className="h-3.5 w-3.5" />
            </Link>
            {isMockMode && <NewProjectDialog />}
          </div>
        </section>
      ) : (
      <section className="grid gap-4 xl:grid-cols-2" aria-label="Lista de projetos">
        {state.projects.map((project) => {
          const scenario = project.scenario;
          const exceeds = scenario ? scenario.p85 > project.targetDays : false;
          const projectPending = state.proposals.filter((proposal) => proposal.projectId === project.id && proposal.status === "PENDING_APPROVAL").length;
          const isProjectManager = (project.userRole ?? session?.role) === "MANAGER";
          const dotColor = !scenario ? "bg-muted-foreground" : (exceeds ? "bg-destructive" : "bg-success");
          const statusTone = !scenario ? "bg-card text-muted-foreground" : "border-success/20 bg-success-soft text-success";
          const statusBadgeClass = scenario && exceeds ? "border-destructive/20 bg-danger-soft text-destructive" : statusTone;
          const statusText = !scenario ? "Pendente" : "Dentro da meta";
          const statusLabel = scenario && exceeds ? "Acima da meta" : statusText;
          const pendingPlural = projectPending > 1 ? "s" : "";
          const pendingLabel = `${projectPending} pendente${pendingPlural}`;
          return (
            <div key={project.id} className="group relative rounded-xl border bg-card p-5 shadow-xs transition-all hover:-translate-y-0.5 hover:border-primary/40 hover:shadow-md">
              <Link to="/projects/$projectId" params={{ projectId: project.id }} className="block">
              <div className="flex items-start justify-between gap-4 pr-10">
                <div className="flex min-w-0 items-center gap-3">{project.iconDataUrl ? <img src={project.iconDataUrl} alt={project.name} className="h-11 w-11 shrink-0 rounded-xl object-cover" /> : <LogoMark className="h-11 w-11 shrink-0" />}<div className="min-w-0"><h2 className="truncate text-base font-semibold tracking-[-0.02em] group-hover:text-primary">{project.name}</h2><p className="mt-1 truncate text-xs text-muted-foreground">{project.description}</p></div></div>
                <ArrowUpRight className="h-4 w-4 shrink-0 text-muted-foreground transition-transform group-hover:-translate-y-0.5 group-hover:translate-x-0.5 group-hover:text-primary" />
              </div>
              <div className="my-5 grid grid-cols-[1fr_auto] items-end gap-4 rounded-lg bg-secondary/45 p-4">
                <div><div className="flex items-center gap-2 text-[10px] uppercase tracking-wider text-muted-foreground">Margem tática P85<span className={cn("h-2 w-2 rounded-full", dotColor)} /></div><div className="mt-2 font-mono text-3xl font-semibold tracking-[-0.06em]">{scenario ? formatNumber(scenario.p85) : "—"}<span className="ml-1 text-xs font-normal tracking-normal text-muted-foreground">d.u.</span></div><div className="mt-1 text-[11px] text-muted-foreground">Meta contratual: {formatNumber(project.targetDays)} d.u.</div></div>
                <div className={cn("rounded-lg border px-3 py-2 text-right", statusBadgeClass)}><div className="text-[9px] font-semibold uppercase tracking-wider">{statusLabel}</div>{scenario && <div className="mt-1 font-mono text-xs">{exceeds ? "+" : "−"}{formatNumber(Math.abs(scenario.p85 - project.targetDays))} d.u.</div>}</div>
              </div>
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[11px] text-muted-foreground"><span className="font-mono">state_version <strong className="text-foreground">v{project.stateVersion}</strong></span><span className="font-mono">baseline <strong className="text-foreground">v{project.baselineVersion}</strong></span><span className="font-mono">c_rev {project.cRev.toFixed(2)}</span><span className="ml-auto flex items-center gap-2">{projectPending > 0 ? <><span className="h-1.5 w-1.5 rounded-full bg-warning" />{pendingLabel}</> : <><ShieldCheck className="h-3.5 w-3.5 text-success" />Sem pendências</>}</span></div>
              {scenario?.isStale && <div className="mt-4 border-t pt-3"><ProposalStatusBadge status="STALE" /><span className="ml-2 text-[10px] text-muted-foreground">Cenário calculado sobre v{scenario.simulatedStateVersion}</span></div>}
              </Link>
              {isProjectManager ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`Excluir projeto ${project.name}`}
                  title="Excluir apenas do Tática"
                  className="absolute right-3 top-3 text-muted-foreground hover:bg-danger-soft hover:text-destructive"
                  onClick={() => setProjectToDelete({ id: project.id, name: project.name, action: "delete" })}
                >
                  <Trash2 className="h-4 w-4" />
                </Button>
              ) : (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={`Sair do projeto ${project.name}`}
                  title="Sair apenas do Tática"
                  className="absolute right-3 top-3 text-muted-foreground hover:bg-danger-soft hover:text-destructive"
                  onClick={() => setProjectToDelete({ id: project.id, name: project.name, action: "leave" })}
                >
                  <LogOut className="h-4 w-4" />
                </Button>
              )}
            </div>
          );
        })}
      </section>
      )}

      <Dialog open={projectToDelete !== null} onOpenChange={(open) => { if (!open && !deleting) setProjectToDelete(null); }}>
        <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden rounded-xl p-5 sm:max-w-md sm:p-6">
          <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
            <DialogTitle className="flex items-center gap-2 text-base">
              <AlertTriangle className="h-4 w-4 text-destructive" />
              {projectToDelete?.action === "leave" ? "Sair do projeto" : "Excluir projeto"}
            </DialogTitle>
            <DialogDescription className="pt-1 text-xs leading-relaxed">
              {projectToDelete?.action === "leave" ? (
                <>
                  Tem certeza que deseja sair de <strong className="text-foreground">{projectToDelete?.name}</strong>? Você sairá <strong className="text-foreground">apenas do Tática</strong> (seu acesso no repositório GitHub não será alterado).
                </>
              ) : (
                <>
                  Tem certeza que deseja excluir <strong className="text-foreground">{projectToDelete?.name}</strong> do seu workspace? O projeto será removido <strong className="text-foreground">apenas do Tática</strong> (seu repositório no GitHub não será afetado) e os registros de auditoria SHA-256 permanecerão preservados para rastreabilidade.
                </>
              )}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="flex-col-reverse gap-2 sm:flex-row sm:gap-2">
            <Button type="button" variant="outline" size="sm" disabled={deleting} onClick={() => setProjectToDelete(null)}>
              Cancelar
            </Button>
            <Button type="button" variant="destructive" size="sm" disabled={deleting} onClick={() => void confirmDelete()}>
              {projectToDelete?.action === "leave" ? <LogOut className="h-3.5 w-3.5" /> : <Trash2 className="h-3.5 w-3.5" />}
              {(() => {
                const actionText = projectToDelete?.action === "leave" ? "Confirmar saída" : "Confirmar exclusão";
                return deleting ? "Processando…" : actionText;
              })()}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  );
}
