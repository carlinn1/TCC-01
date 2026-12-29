import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { Activity, AlertTriangle, Boxes, Calculator, ChevronRight, CircleGauge, ClipboardCheck, FileClock, Flag, Github, Link2, LogOut, Menu, Moon, RotateCcw, ShieldCheck, Sparkles, Sun, User, Users, X } from "lucide-react";
import { toast } from "sonner";
import { Logo, LogoMark } from "@/components/logo";
import { RoleBadge } from "@/components/common";
import { NotificationsBell } from "@/components/notifications-dialog";
import { Button } from "@/components/ui/button";
import { useDemo } from "@/lib/demo-store";
import { isMockMode } from "@/lib/api-client";
import { cn } from "@/lib/utils";

const navClass = "flex h-10 items-center gap-3 rounded-lg px-3 text-[13px] font-medium text-sidebar-foreground/75 transition-colors hover:bg-sidebar-accent hover:text-sidebar-accent-foreground";
const activeClass = "bg-sidebar-accent text-sidebar-accent-foreground";

function ProjectNavigation({ projectId, onNavigate }: { projectId: string; onNavigate?: (() => void) | undefined }) {
  const { state } = useDemo();
  const pending = state.proposals.filter((proposal) => proposal.projectId === projectId && proposal.status === "PENDING_APPROVAL").length;
  const drafts = state.draftRisks.filter((draft) => draft.projectId === projectId && draft.status === "ACTIVE").length;
  return (
    <nav className="space-y-1" aria-label="Navegação do projeto">
      <Link to="/projects/$projectId" params={{ projectId }} activeOptions={{ exact: true }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <CircleGauge className="h-4 w-4" />Dashboard tático
      </Link>
      <Link to="/projects/$projectId/assistant" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Sparkles className="h-4 w-4" />Assistente IA
      </Link>
      <Link to="/projects/$projectId/approvals" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <ClipboardCheck className="h-4 w-4" /><span className="flex-1">Aprovações</span>
        {pending > 0 && <span className="grid h-5 min-w-5 place-items-center rounded-full bg-warning px-1 font-mono text-[9px] font-bold text-warning-foreground">{pending}</span>}
      </Link>
      <Link to="/projects/$projectId/draft-risks" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Boxes className="h-4 w-4" /><span className="flex-1">Riscos em quarentena</span>
        {drafts > 0 && <span className="font-mono text-[10px] text-muted-foreground">{drafts}</span>}
      </Link>
      <Link to="/projects/$projectId/audit" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <FileClock className="h-4 w-4" />Eventos e auditoria
      </Link>
      <Link to="/projects/$projectId/team" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Users className="h-4 w-4" />Equipe &amp; GitHub
      </Link>
      <div className="mt-4 mb-1 px-3 text-[9px] font-semibold uppercase tracking-[0.16em] text-muted-foreground">Fluxo GitHub</div>
      <Link to="/projects/$projectId/activity" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Activity className="h-4 w-4" />Atividade
      </Link>
      <Link to="/projects/$projectId/estimates" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Calculator className="h-4 w-4" />Estimativas
      </Link>
      <Link to="/projects/$projectId/unlinked" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Link2 className="h-4 w-4" />Sem vínculo
      </Link>
      <Link to="/projects/$projectId/bottlenecks" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <AlertTriangle className="h-4 w-4" />Gargalos
      </Link>
      <Link to="/projects/$projectId/milestones" params={{ projectId }} className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
        <Flag className="h-4 w-4" />Marcos
      </Link>
    </nav>
  );
}

function SidebarContent({ projectId, onNavigate }: { projectId?: string | undefined; onNavigate?: (() => void) | undefined }) {
  const { state, resetDemo } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-[72px] items-center border-b px-5"><Link to="/projects" aria-label="Tática · projetos"><Logo /></Link></div>
      <div className="scrollbar-subtle flex-1 overflow-y-auto p-4">
        <div className="mb-2 px-3 text-[9px] font-semibold uppercase tracking-[0.16em] text-muted-foreground">Workspace</div>
        <Link to="/projects" className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
          <Boxes className="h-4 w-4" /><span className="flex-1">Projetos</span><span className="font-mono text-[10px] text-muted-foreground">{state.projects.length}</span>
        </Link>
        <Link to="/profile" className={navClass} activeProps={{ className: cn(navClass, activeClass) }} onClick={onNavigate}>
          <User className="h-4 w-4" /><span className="flex-1">Meu Perfil</span>
        </Link>
        {project && (
          <div className="mt-6">
            <div className="mb-2 px-3 text-[9px] font-semibold uppercase tracking-[0.16em] text-muted-foreground">Projeto selecionado</div>
            <div className="mb-3 rounded-lg border bg-card p-3">
              <div className="flex items-center gap-2">
                <span className="grid h-7 w-7 shrink-0 place-items-center rounded-md bg-accent font-mono text-[9px] font-bold text-accent-foreground">{project.code}</span>
                <div className="min-w-0"><div className="truncate text-xs font-semibold">{project.name}</div><div className="mt-0.5 font-mono text-[9px] text-muted-foreground">state v{project.stateVersion} · base v{project.baselineVersion}</div></div>
              </div>
            </div>
            <ProjectNavigation projectId={project.id} onNavigate={onNavigate} />
          </div>
        )}
      </div>
      <div className="p-4">
        <div className="rounded-lg border border-primary/20 bg-accent/55 p-3">
          <div className="flex items-center gap-2 text-[11px] font-semibold text-accent-foreground"><ShieldCheck className="h-4 w-4" />Governança fail-closed</div>
          <p className="mt-1.5 text-[10px] leading-4 text-muted-foreground">Nenhuma saída de IA altera a linha de base sem aprovação humana.</p>
        </div>
        {isMockMode && (
          <Button variant="ghost" size="sm" className="mt-2 w-full justify-start text-[11px] text-muted-foreground" onClick={() => { resetDemo(); toast.success("Dados de demonstração restaurados."); }}><RotateCcw />Restaurar dados demo</Button>
        )}
      </div>
    </div>
  );
}

export function AppShell({ children, projectId }: { children: ReactNode; projectId?: string }) {
  const { session, hydrated, logout, theme, toggleTheme, state } = useDemo();
  const [mobileOpen, setMobileOpen] = useState(false);
  const navigate = useNavigate();
  const project = state.projects.find((item) => item.id === projectId);
  const pending = project ? state.proposals.filter((proposal) => proposal.projectId === project.id && proposal.status === "PENDING_APPROVAL").length : 0;

  useEffect(() => {
    if (hydrated && !session) void navigate({ to: "/login", search: { reason: "session" } });
  }, [hydrated, session, navigate]);

  if (!hydrated || !session) {
    return <div className="grid min-h-screen place-items-center bg-background"><div className="flex flex-col items-center gap-4"><LogoMark className="animate-pulse" /><span className="text-xs text-muted-foreground">{hydrated ? "Redirecionando para o acesso…" : "Preparando ambiente seguro…"}</span></div></div>;
  }

  return (
    <div className="min-h-screen bg-background lg:grid lg:grid-cols-[244px_minmax(0,1fr)]">
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-[244px] border-r bg-sidebar lg:block"><SidebarContent projectId={projectId} /></aside>
      {mobileOpen && (
        <div className="fixed inset-0 z-50 lg:hidden">
          <button className="absolute inset-0 h-full w-full cursor-default bg-foreground/35" aria-label="Fechar menu" onClick={() => setMobileOpen(false)} />
          <aside className="relative h-full w-[280px] border-r bg-sidebar shadow-xl" role="dialog" aria-modal="true" aria-label="Menu principal">
            <Button variant="ghost" size="icon-sm" className="absolute right-3 top-4 z-10" onClick={() => setMobileOpen(false)} aria-label="Fechar navegação"><X /></Button>
            <SidebarContent projectId={projectId} onNavigate={() => setMobileOpen(false)} />
          </aside>
        </div>
      )}
      <div className="min-w-0 lg:col-start-2">
        <header className="sticky top-0 z-20 flex h-16 items-center gap-3 border-b bg-background/95 px-4 backdrop-blur sm:px-6">
          <Button variant="ghost" size="icon-sm" className="lg:hidden" onClick={() => setMobileOpen(true)} aria-label="Abrir navegação"><Menu /></Button>
          <div className="min-w-0 flex-1">
            {project ? (
              <div className="flex items-center gap-2 text-xs"><Link to="/projects" className="hidden text-muted-foreground hover:text-foreground sm:inline">Projetos</Link><ChevronRight className="hidden h-3 w-3 text-muted-foreground sm:block" /><span className="truncate font-medium">{project.name}</span><span className="hidden rounded bg-secondary px-1.5 py-0.5 font-mono text-[9px] text-muted-foreground sm:inline">v{project.stateVersion}</span></div>
            ) : <div className="text-xs font-medium text-muted-foreground">Portfólio de projetos</div>}
          </div>
          {isMockMode && <span className="hidden rounded-md border border-warning/25 bg-warning-soft px-2 py-1 font-mono text-[9px] text-warning sm:inline">DEMO</span>}
          {project && <div className="hidden items-center gap-1.5 text-[10px] text-muted-foreground xl:flex"><Github className="h-3.5 w-3.5" /><span className="font-mono">{project.repository}</span><span className="h-1.5 w-1.5 rounded-full bg-success" /></div>}
          <Button variant="ghost" size="icon-sm" onClick={toggleTheme} aria-label={theme === "light" ? "Ativar modo escuro" : "Ativar modo claro"} title={theme === "light" ? "Modo escuro" : "Modo claro"}>{theme === "light" ? <Moon /> : <Sun />}</Button>
          <NotificationsBell proposalCount={pending} projectId={project?.id} />
          <Link to="/profile" className="hidden items-center gap-2 border-l pl-3 transition-opacity hover:opacity-80 sm:flex" title="Abrir Meu Perfil">
            {session.avatarDataUrl ? (
              <img src={session.avatarDataUrl} alt={session.name} className="h-8 w-8 rounded-full object-cover" />
            ) : (
              <div className="grid h-8 w-8 place-items-center rounded-full bg-secondary text-[11px] font-semibold">{session.name.split(" ").map((part) => part[0]).join("").slice(0, 2)}</div>
            )}
            <div className="hidden md:block"><div className="max-w-32 truncate text-xs font-medium">{session.name}</div><RoleBadge role={project?.userRole ?? session.role} className="mt-0.5 border-0 bg-transparent p-0" /></div>
          </Link>
          <Button variant="ghost" size="icon-sm" onClick={() => { logout(); void navigate({ to: "/login" }); }} aria-label="Sair" title="Encerrar sessão"><LogOut /></Button>
        </header>
        <main className="mx-auto w-full max-w-[1560px] p-4 sm:p-6 lg:p-8">{children}</main>
      </div>
    </div>
  );
}
