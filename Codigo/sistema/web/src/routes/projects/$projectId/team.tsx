import { useEffect, useId, useState, type FormEvent } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { AlertTriangle, Github, RefreshCw, Send, ShieldCheck, Trash2, UserPlus, Users } from "lucide-react";
import { toast } from "sonner";
import { PageHeader, RoleBadge, showError } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";

export const Route = createFileRoute("/projects/$projectId/team")({
  head: () => ({
    meta: [
      { title: "Equipe & GitHub · Tática" },
      { name: "description", content: "Gerencie membros do projeto e papéis derivados do repositório GitHub." },
    ],
  }),
  component: TeamPage,
});

interface ProjectMemberItem {
  user_id: string;
  name: string;
  email: string;
  role: Role;
  github_username?: string;
}

interface GitHubCollaboratorItem {
  login: string;
  avatar_url: string;
  derived_role: Role;
}

interface ProjectInviteItem {
  id: string;
  github_username: string;
  role: Role;
  status: "PENDING" | "ACCEPTED" | "DECLINED";
}

interface PendingRoleChange {
  label: string;
  email?: string;
  github_username?: string;
  nextRole: Role;
  isSelf: boolean;
}

const ROLE_LABELS: Record<Role, string> = {
  MANAGER: "Gestor",
  DEVELOPER: "Desenvolvedor",
  AUDITOR: "Auditor",
};

function TeamPage() {
  const { projectId } = Route.useParams();
  const { state, session } = useDemo();
  const project = state.projects.find((p) => p.id === projectId);
  const isManager = (project?.userRole ?? session?.role) === "MANAGER";
  const [members, setMembers] = useState<ProjectMemberItem[]>([]);
  const [collaborators, setCollaborators] = useState<GitHubCollaboratorItem[]>([]);
  const [invites, setInvites] = useState<ProjectInviteItem[]>([]);
  const [invitingLogin, setInvitingLogin] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<Role>("DEVELOPER");
  const [submitting, setSubmitting] = useState(false);
  const [pendingChange, setPendingChange] = useState<PendingRoleChange | null>(null);
  const [pendingRemoval, setPendingRemoval] = useState<ProjectMemberItem | null>(null);
  const managerCount = members.filter((m) => m.role === "MANAGER").length;
  const id = useId();

  const loadData = async () => {
    if (isMockMode) return;
    setLoading(true);
    try {
      const mList = await apiRequest<ProjectMemberItem[]>(`/api/v1/projects/${projectId}/members`);
      setMembers(Array.isArray(mList) ? mList : []);
      if (isManager) {
        const [cList, iList] = await Promise.all([
          apiRequest<GitHubCollaboratorItem[]>(`/api/v1/projects/${projectId}/github/collaborators`).catch(() => []),
          apiRequest<ProjectInviteItem[]>(`/api/v1/projects/${projectId}/invites`).catch(() => []),
        ]);
        setCollaborators(Array.isArray(cList) ? cList : []);
        setInvites(Array.isArray(iList) ? iList : []);
      }
    } catch (error) {
      showError(error);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectId, isManager]);

  const handleInvite = async (event: FormEvent) => {
    event.preventDefault();
    if (!inviteEmail.trim()) return;
    setSubmitting(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/members`, {
        method: "POST",
        body: JSON.stringify({ email: inviteEmail.trim(), role: inviteRole }),
      });
      toast.success(`Papel ${inviteRole} atribuído para ${inviteEmail.trim()}.`);
      setInviteEmail("");
      await loadData();
    } catch (error) {
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  const requestMemberRoleChange = (email: string, label: string, nextRole: Role) => {
    const isSelf = session?.email.toLowerCase() === email.toLowerCase();
    setPendingChange({ label, email, nextRole, isSelf });
  };

  const requestCollaboratorRoleChange = (login: string, nextRole: Role) => {
    const isSelf = (session?.githubUsername ?? "").toLowerCase() === login.toLowerCase();
    setPendingChange({ label: `@${login}`, github_username: login, nextRole, isSelf });
  };

  const handleSendInvite = async (login: string, role: Role) => {
    setInvitingLogin(login);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/invites`, {
        method: "POST",
        body: JSON.stringify({ github_username: login, role }),
      });
      toast.success(`Notificação de convite enviada para @${login}.`);
      await loadData();
    } catch (error) {
      showError(error);
    } finally {
      setInvitingLogin(null);
    }
  };

  const confirmRoleChange = async () => {
    if (!pendingChange) return;
    setSubmitting(true);
    try {
      const payload = pendingChange.email
        ? { email: pendingChange.email, role: pendingChange.nextRole }
        : { github_username: pendingChange.github_username, role: pendingChange.nextRole };
      await apiRequest(`/api/v1/projects/${projectId}/members`, {
        method: "POST",
        body: JSON.stringify(payload),
      });
      toast.success(`Papel de ${pendingChange.label} atualizado para ${ROLE_LABELS[pendingChange.nextRole]}.`);
      setPendingChange(null);
      await loadData();
    } catch (error) {
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  const confirmRemoveMember = async () => {
    if (!pendingRemoval) return;
    setSubmitting(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/members/${pendingRemoval.user_id}`, {
        method: "DELETE",
      });
      toast.success(`${pendingRemoval.name || pendingRemoval.email} removido do projeto no Tática.`);
      setPendingRemoval(null);
      await loadData();
    } catch (error) {
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  if (!project) return null;

  return (
    <>
      <PageHeader
        eyebrow={`${project.code} · Governança de acesso`}
        title="Equipe & Colaboradores GitHub"
        description={`Papéis por projeto derivados do repositório ${project.repository}.`}
        actions={
          <Button variant="outline" size="sm" disabled={loading} onClick={() => void loadData()}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            Atualizar
          </Button>
        }
      />

      <div className="grid gap-5 lg:grid-cols-2">
        <section className="rounded-xl border bg-card p-5">
          <div className="mb-4 flex items-center justify-between">
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <Users className="h-4 w-4 text-primary" />
              Membros do Projeto ({members.length})
            </h2>
          </div>
          {members.length === 0 ? (
            <p className="text-xs text-muted-foreground">Nenhum membro listado ainda.</p>
          ) : (
            <div className="space-y-2">
              {members.map((m) => (
                <div key={m.user_id} className="flex items-center justify-between gap-3 rounded-lg border bg-background p-3">
                  <div className="min-w-0">
                    <div className="truncate text-xs font-semibold">{m.name}</div>
                    <div className="truncate text-[11px] text-muted-foreground">
                      {m.email}
                      {m.github_username ? ` · @${m.github_username}` : ""}
                    </div>
                  </div>
                  {isManager && !isMockMode ? (
                    <div className="flex shrink-0 items-center gap-2">
                      <Select value={m.role} disabled={submitting} onValueChange={(v) => requestMemberRoleChange(m.email, m.name || m.email, v as Role)}>
                        <SelectTrigger className="h-8 w-36 text-xs"><SelectValue /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="MANAGER">Gestor</SelectItem>
                          <SelectItem value="DEVELOPER">Desenvolvedor</SelectItem>
                          <SelectItem value="AUDITOR">Auditor</SelectItem>
                        </SelectContent>
                      </Select>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        className="text-muted-foreground hover:bg-danger-soft hover:text-destructive"
                        disabled={submitting || (m.role === "MANAGER" && managerCount <= 1)}
                        title={m.role === "MANAGER" && managerCount <= 1 ? "Não é possível remover o único Gestor do projeto" : `Remover ${m.name || m.email} do Tática`}
                        aria-label={`Remover ${m.name || m.email}`}
                        onClick={() => setPendingRemoval(m)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  ) : (
                    <RoleBadge role={m.role} />
                  )}
                </div>
              ))}
            </div>
          )}

          {isManager && !isMockMode && (
            <form onSubmit={handleInvite} className="mt-5 space-y-3 border-t pt-4">
              <div className="flex items-center gap-1.5 text-xs font-semibold">
                <UserPlus className="h-3.5 w-3.5 text-primary" />
                Definir ou convidar membro pelo e-mail
              </div>
              <div className="grid gap-2 sm:grid-cols-[1fr_140px]">
                <div>
                  <Label htmlFor={`${id}-email`} className="sr-only">E-mail</Label>
                  <Input
                    id={`${id}-email`}
                    type="email"
                    placeholder="colaborador@dominio.com"
                    value={inviteEmail}
                    onChange={(e) => setInviteEmail(e.target.value)}
                    required
                    className="h-9 text-xs"
                  />
                </div>
                <Select value={inviteRole} onValueChange={(v) => setInviteRole(v as Role)}>
                  <SelectTrigger className="h-9 text-xs"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="MANAGER">Gestor</SelectItem>
                    <SelectItem value="DEVELOPER">Desenvolvedor</SelectItem>
                    <SelectItem value="AUDITOR">Auditor</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <Button type="submit" size="sm" disabled={submitting}>
                <ShieldCheck className="h-3.5 w-3.5" />
                {submitting ? "Salvando…" : "Salvar papel no projeto"}
              </Button>
            </form>
          )}
        </section>

        <section className="rounded-xl border bg-card p-5">
          <div className="mb-4 flex items-center justify-between">
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <Github className="h-4 w-4 text-primary" />
              Colaboradores do Repositório GitHub ({collaborators.length})
            </h2>
          </div>
          {!isManager ? (
            <p className="text-xs text-muted-foreground">Apenas o Gestor (admin/maintain no repositório) pode consultar e gerenciar colaboradores do GitHub.</p>
          ) : collaborators.length === 0 ? (
            <p className="text-xs text-muted-foreground">Nenhum colaborador retornado pela API do GitHub para este repositório.</p>
          ) : (
            <div className="space-y-2">
              {collaborators.map((c) => {
                const linkedMember = members.find((m) => (m.github_username ?? "").toLowerCase() === c.login.toLowerCase());
                const lastInvite = invites.find((inv) => inv.github_username.toLowerCase() === c.login.toLowerCase());
                const effectiveRole = linkedMember?.role ?? c.derived_role;
                const statusLabel = linkedMember
                  ? "Membro ativo no projeto"
                  : lastInvite?.status === "PENDING"
                    ? "Convite pendente"
                    : lastInvite?.status === "DECLINED"
                      ? "Convite recusado"
                      : "Derivado do repositório GitHub";
                return (
                  <div key={c.login} className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-background p-3">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <div className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-secondary font-mono text-[11px] font-semibold">
                        {c.login.slice(0, 2).toUpperCase()}
                      </div>
                      <div className="min-w-0">
                        <div className="truncate font-mono text-xs font-medium">@{c.login}</div>
                        <div className="truncate text-[11px] text-muted-foreground">{statusLabel}</div>
                      </div>
                    </div>
                    <div className="flex items-center gap-2">
                      {isManager && !isMockMode && !linkedMember && (
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          className="h-8 gap-1.5 text-xs"
                          disabled={invitingLogin === c.login}
                          onClick={() => void handleSendInvite(c.login, effectiveRole)}
                        >
                          <Send className="h-3 w-3" />
                          {(() => {
                            const hasPrevious = lastInvite?.status === "DECLINED" || lastInvite?.status === "PENDING";
                            const idleText = hasPrevious ? "Reenviar" : "Convidar";
                            return invitingLogin === c.login ? "Enviando…" : idleText;
                          })()}
                        </Button>
                      )}
                      {isManager && !isMockMode ? (
                        <Select
                          value={effectiveRole}
                          disabled={submitting}
                          onValueChange={(v) => requestCollaboratorRoleChange(c.login, v as Role)}
                        >
                          <SelectTrigger className="h-8 w-36 text-xs"><SelectValue /></SelectTrigger>
                          <SelectContent>
                            <SelectItem value="MANAGER">Gestor</SelectItem>
                            <SelectItem value="DEVELOPER">Desenvolvedor</SelectItem>
                            <SelectItem value="AUDITOR">Auditor</SelectItem>
                          </SelectContent>
                        </Select>
                      ) : (
                        <RoleBadge role={effectiveRole} />
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>
      </div>

      <Dialog open={pendingChange !== null} onOpenChange={(open) => { if (!open && !submitting) setPendingChange(null); }}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-base">
              {pendingChange?.isSelf ? (
                <AlertTriangle className="h-4 w-4 text-amber-500" />
              ) : (
                <ShieldCheck className="h-4 w-4 text-primary" />
              )}
              {pendingChange?.isSelf ? "Confirmar alteração do seu cargo" : "Confirmar alteração de cargo"}
            </DialogTitle>
            <DialogDescription className="pt-1 text-xs leading-relaxed">
              {pendingChange?.isSelf ? (
                <>
                  Você está alterando seu <strong className="text-foreground">próprio cargo</strong> neste projeto para{" "}
                  <strong className="text-foreground">{ROLE_LABELS[pendingChange.nextRole]}</strong>. Se houver outro Gestor ativo, você perderá permissões administrativas.
                </>
              ) : (
                <>
                  Deseja definir o cargo de <strong className="text-foreground">{pendingChange?.label}</strong> neste projeto como{" "}
                  <strong className="text-foreground">{pendingChange ? ROLE_LABELS[pendingChange.nextRole] : ""}</strong>?
                </>
              )}
            </DialogDescription>
          </DialogHeader>
          {pendingChange && (
            <div className="flex items-center justify-between rounded-lg border bg-muted/40 px-3 py-2.5 text-xs">
              <span className="text-muted-foreground">Novo papel no projeto</span>
              <RoleBadge role={pendingChange.nextRole} />
            </div>
          )}
          <DialogFooter className="gap-2 sm:gap-0">
            <Button type="button" variant="outline" size="sm" disabled={submitting} onClick={() => setPendingChange(null)}>
              Cancelar
            </Button>
            <Button
              type="button"
              size="sm"
              variant={pendingChange?.isSelf ? "destructive" : "default"}
              disabled={submitting}
              onClick={() => void confirmRoleChange()}
            >
              {submitting ? "Aplicando…" : "Confirmar alteração"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={pendingRemoval !== null} onOpenChange={(open) => { if (!open && !submitting) setPendingRemoval(null); }}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-base">
              <AlertTriangle className="h-4 w-4 text-destructive" />
              Remover membro do projeto
            </DialogTitle>
            <DialogDescription className="pt-1 text-xs leading-relaxed">
              Remover <strong className="text-foreground">{pendingRemoval?.name || pendingRemoval?.email}</strong> apenas do Tática? O acesso no GitHub <strong className="text-foreground">não será alterado</strong> e o colaborador poderá ser convidado novamente se permanecer no repositório.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="gap-2 sm:gap-0">
            <Button type="button" variant="outline" size="sm" disabled={submitting} onClick={() => setPendingRemoval(null)}>
              Cancelar
            </Button>
            <Button type="button" variant="destructive" size="sm" disabled={submitting} onClick={() => void confirmRemoveMember()}>
              <Trash2 className="h-3.5 w-3.5" />
              {submitting ? "Removendo…" : "Remover do Tática"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
