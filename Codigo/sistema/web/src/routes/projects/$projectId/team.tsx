import { useEffect, useId, useState, type ChangeEvent, type FormEvent } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { AlertTriangle, Crown, Github, ImagePlus, LogOut, RefreshCw, Send, ShieldCheck, Trash2, UserPlus, Users } from "lucide-react";
import { LogoMark } from "@/components/logo";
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
  is_repo_owner?: boolean;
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
  const navigate = useNavigate();
  const { state, session, refreshProjects, leaveProject } = useDemo();
  const project = state.projects.find((p) => p.id === projectId);
  const isManager = (project?.userRole ?? session?.role) === "MANAGER";
  const [members, setMembers] = useState<ProjectMemberItem[]>([]);
  const [collaborators, setCollaborators] = useState<GitHubCollaboratorItem[]>([]);
  const [invites, setInvites] = useState<ProjectInviteItem[]>([]);
  const [invitingLogin, setInvitingLogin] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<Role>("AUDITOR");
  const [submitting, setSubmitting] = useState(false);
  const [pendingChange, setPendingChange] = useState<PendingRoleChange | null>(null);
  const [pendingRemoval, setPendingRemoval] = useState<ProjectMemberItem | null>(null);
  const [leaveOpen, setLeaveOpen] = useState(false);
  const [uploadingIcon, setUploadingIcon] = useState(false);
  const managerCount = members.filter((m) => m.role === "MANAGER").length;
  const currentMember = members.find((m) => m.email.toLowerCase() === (session?.email ?? "").toLowerCase());
  const canLeaveCurrentProject = !isMockMode && currentMember !== undefined && !currentMember.is_repo_owner && !(currentMember.role === "MANAGER" && managerCount <= 1);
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
    const raw = inviteEmail.trim();
    if (!raw) return;
    setSubmitting(true);
    try {
      const isEmail = raw.includes("@") && !raw.startsWith("@");
      const payload = isEmail
        ? { email: raw, role: inviteRole }
        : { github_username: raw.replace(/^@/, ""), role: inviteRole };
      await apiRequest(`/api/v1/projects/${projectId}/invites`, {
        method: "POST",
        body: JSON.stringify(payload),
      });
      toast.success(`Convite enviado para ${raw} como ${ROLE_LABELS[inviteRole]}.`);
      setInviteEmail("");
      await loadData();
    } catch (error) {
      showError(error);
    } finally {
      setSubmitting(false);
    }
  };

  const handleProjectIconUpload = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;
    if (!["image/png", "image/jpeg", "image/webp"].includes(file.type)) {
      toast.error("Use uma imagem PNG, JPEG ou WebP.");
      return;
    }
    if (file.size > 1024 * 1024) {
      toast.error("A imagem deve ter no máximo 1 MB.");
      return;
    }
    const reader = new FileReader();
    reader.onload = async () => {
      if (typeof reader.result !== "string") return;
      setUploadingIcon(true);
      try {
        await apiRequest(`/api/v1/projects/${projectId}/icon`, {
          method: "PATCH",
          body: JSON.stringify({ icon_data_url: reader.result }),
        });
        await refreshProjects();
        toast.success("Imagem do projeto salva no banco de dados.");
      } catch (error) {
        showError(error);
      } finally {
        setUploadingIcon(false);
      }
    };
    reader.readAsDataURL(file);
  };

  const resetProjectIcon = async () => {
    setUploadingIcon(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/icon`, {
        method: "PATCH",
        body: JSON.stringify({ icon_data_url: "" }),
      });
      await refreshProjects();
      toast.success("Ícone padrão do Tática restaurado.");
    } catch (error) {
      showError(error);
    } finally {
      setUploadingIcon(false);
    }
  };

  const confirmLeave = async () => {
    setSubmitting(true);
    try {
      await leaveProject(projectId);
      setLeaveOpen(false);
      toast.success("Você saiu do projeto no Tática.");
      void navigate({ to: "/projects" });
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
          <div className="flex flex-wrap items-center gap-2">
            {canLeaveCurrentProject && (
              <Button variant="outline" size="sm" className="text-destructive hover:bg-danger-soft hover:text-destructive" onClick={() => setLeaveOpen(true)}>
                <LogOut className="h-3.5 w-3.5" />
                Sair do projeto
              </Button>
            )}
            <Button variant="outline" size="sm" disabled={loading} onClick={() => void loadData()}>
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              Atualizar
            </Button>
          </div>
        }
      />

      {isManager && !isMockMode && (
        <section className="mb-5 flex flex-wrap items-center gap-4 rounded-xl border bg-card p-5">
          {project.iconDataUrl ? (
            <img src={project.iconDataUrl} alt={project.name} className="h-14 w-14 shrink-0 rounded-full border object-cover" />
          ) : (
            <div className="grid h-14 w-14 shrink-0 place-items-center overflow-hidden rounded-full border bg-muted/40">
              <LogoMark className="h-10 w-10" />
            </div>
          )}
          <div className="min-w-0 flex-1">
            <div className="truncate text-sm font-semibold">{project.name}</div>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <label className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-md border bg-background px-3 text-xs font-medium hover:bg-muted">
                <ImagePlus className="h-3.5 w-3.5" />
                {uploadingIcon ? "Salvando…" : "Alterar imagem (PNG/JPEG/WebP ≤ 1 MB)"}
                <input type="file" accept="image/png,image/jpeg,image/webp" className="hidden" disabled={uploadingIcon} onChange={handleProjectIconUpload} />
              </label>
              {project.iconDataUrl && (
                <Button type="button" variant="ghost" size="sm" disabled={uploadingIcon} onClick={() => void resetProjectIcon()}>
                  Remover imagem
                </Button>
              )}
            </div>
          </div>
        </section>
      )}

      <div className="grid gap-5 lg:grid-cols-2">
        <section className="min-w-0 rounded-xl border bg-card p-4 sm:p-5">
          <div className="mb-4 flex items-center justify-between">
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <Users className="h-4 w-4 shrink-0 text-primary" />
              Membros do Projeto ({members.length})
            </h2>
          </div>
          {members.length === 0 ? (
            <p className="text-xs text-muted-foreground">Nenhum membro listado ainda.</p>
          ) : (
            <div className="space-y-2">
              {members.map((m) => (
                <div key={m.user_id} className="flex min-w-0 flex-col gap-3 rounded-lg border bg-background p-3 sm:flex-row sm:items-center sm:justify-between">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5 text-xs font-semibold">
                      <span className="min-w-0 break-words sm:truncate">{m.name}</span>
                      {m.is_repo_owner && (
                        <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-warning-soft px-2 py-0.5 font-mono text-[9px] font-semibold text-warning">
                          <Crown className="h-2.5 w-2.5" />
                          Dono
                        </span>
                      )}
                    </div>
                    <div className="min-w-0 break-all text-[11px] text-muted-foreground sm:truncate">
                      {m.email}
                      {m.github_username ? ` · @${m.github_username}` : ""}
                    </div>
                  </div>
                  {isManager && !isMockMode ? (
                    <div className="flex w-full shrink-0 items-center justify-between gap-2 sm:w-auto sm:justify-end">
                      <Select value={m.role} disabled={submitting || (Boolean(m.is_repo_owner) && m.email.toLowerCase() !== (session?.email ?? "").toLowerCase())} onValueChange={(v) => requestMemberRoleChange(m.email, m.name || m.email, v as Role)}>
                        <SelectTrigger className="h-10 min-w-0 flex-1 text-base sm:h-8 sm:w-36 sm:flex-none sm:text-xs"><SelectValue /></SelectTrigger>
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
                        className="h-10 w-10 shrink-0 text-muted-foreground hover:bg-danger-soft hover:text-destructive sm:h-8 sm:w-8"
                        disabled={submitting || Boolean(m.is_repo_owner) || (m.role === "MANAGER" && managerCount <= 1)}
                        title={m.is_repo_owner ? "O dono do repositório só pode ser removido transferindo a posse no GitHub" : m.role === "MANAGER" && managerCount <= 1 ? "Não é possível remover o único Gestor do projeto" : `Remover ${m.name || m.email} do Tática`}
                        aria-label={`Remover ${m.name || m.email}`}
                        onClick={() => setPendingRemoval(m)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  ) : (
                    <div className="shrink-0"><RoleBadge role={m.role} /></div>
                  )}
                </div>
              ))}
            </div>
          )}

          {isManager && !isMockMode && (
            <form onSubmit={handleInvite} className="mt-5 min-w-0 space-y-3 border-t pt-4">
              <div className="flex items-center gap-1.5 text-xs font-semibold">
                <UserPlus className="h-3.5 w-3.5 shrink-0 text-primary" />
                Convidar usuário do Tática (@login ou e-mail)
              </div>
              <p className="text-[11px] leading-4 text-muted-foreground">
                Para acompanhar como <strong>Auditor</strong> (ex.: professor/banca), não é necessário ter acesso no repositório GitHub.
              </p>
              <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_140px]">
                <div className="min-w-0">
                  <Label htmlFor={`${id}-email`} className="sr-only">@login ou e-mail</Label>
                  <Input
                    id={`${id}-email`}
                    type="text"
                    placeholder="@paulocerqr ou email@dominio.com"
                    value={inviteEmail}
                    onChange={(e) => setInviteEmail(e.target.value)}
                    required
                    className="h-10 w-full min-w-0 text-base sm:h-9 sm:text-xs"
                  />
                </div>
                <Select value={inviteRole} onValueChange={(v) => setInviteRole(v as Role)}>
                  <SelectTrigger className="h-10 w-full min-w-0 text-base sm:h-9 sm:text-xs"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="AUDITOR">Auditor</SelectItem>
                    <SelectItem value="DEVELOPER">Desenvolvedor</SelectItem>
                    <SelectItem value="MANAGER">Gestor</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button type="submit" size="sm" disabled={submitting} className="h-10 w-full sm:h-8 sm:w-auto">
                  <Send className="h-3.5 w-3.5" />
                  {submitting ? "Enviando…" : "Enviar convite"}
                </Button>
              </div>
            </form>
          )}
        </section>

        <section className="min-w-0 rounded-xl border bg-card p-4 sm:p-5">
          <div className="mb-4 flex items-center justify-between">
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              <Github className="h-4 w-4 shrink-0 text-primary" />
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
                  <div key={c.login} className="flex min-w-0 flex-col gap-3 rounded-lg border bg-background p-3 sm:flex-row sm:items-center sm:justify-between">
                    <div className="flex min-w-0 items-center gap-2.5">
                      <div className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-secondary font-mono text-[11px] font-semibold">
                        {c.login.slice(0, 2).toUpperCase()}
                      </div>
                      <div className="min-w-0">
                        <div className="truncate font-mono text-xs font-medium">@{c.login}</div>
                        <div className="truncate text-[11px] text-muted-foreground">{statusLabel}</div>
                      </div>
                    </div>
                    <div className="flex w-full shrink-0 flex-wrap items-center gap-2 sm:w-auto sm:flex-nowrap sm:justify-end">
                      {isManager && !isMockMode && !linkedMember && (
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          className="h-10 flex-1 gap-1.5 text-xs sm:h-8 sm:flex-none"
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
                          <SelectTrigger className="h-10 min-w-0 flex-1 text-base sm:h-8 sm:w-36 sm:flex-none sm:text-xs"><SelectValue /></SelectTrigger>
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
        <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-md sm:p-6">
          <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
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
        <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-md sm:p-6">
          <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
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

      <Dialog open={leaveOpen} onOpenChange={(open) => { if (!open && !submitting) setLeaveOpen(false); }}>
        <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-md sm:p-6">
          <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
            <DialogTitle className="flex items-center gap-2 text-base">
              <LogOut className="h-4 w-4 text-destructive" />
              Sair do projeto
            </DialogTitle>
            <DialogDescription className="pt-1 text-xs leading-relaxed">
              Tem certeza que deseja sair de <strong className="text-foreground">{project.name}</strong>? Você sairá <strong className="text-foreground">apenas do Tática</strong> — seu acesso no repositório GitHub não será alterado.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter className="gap-2 sm:gap-0">
            <Button type="button" variant="outline" size="sm" disabled={submitting} onClick={() => setLeaveOpen(false)}>
              Cancelar
            </Button>
            <Button type="button" variant="destructive" size="sm" disabled={submitting} onClick={() => void confirmLeave()}>
              <LogOut className="h-3.5 w-3.5" />
              {submitting ? "Saindo…" : "Confirmar saída"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
