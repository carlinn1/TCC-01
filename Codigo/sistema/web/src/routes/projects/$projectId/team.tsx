import { useEffect, useId, useState, type FormEvent } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { Github, RefreshCw, ShieldCheck, UserPlus, Users } from "lucide-react";
import { toast } from "sonner";
import { PageHeader, RoleBadge, showError } from "@/components/common";
import { Button } from "@/components/ui/button";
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

function TeamPage() {
  const { projectId } = Route.useParams();
  const { state, session } = useDemo();
  const project = state.projects.find((p) => p.id === projectId);
  const isManager = (project?.userRole ?? session?.role) === "MANAGER";
  const [members, setMembers] = useState<ProjectMemberItem[]>([]);
  const [collaborators, setCollaborators] = useState<GitHubCollaboratorItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<Role>("DEVELOPER");
  const [submitting, setSubmitting] = useState(false);
  const id = useId();

  const loadData = async () => {
    if (isMockMode) return;
    setLoading(true);
    try {
      const mList = await apiRequest<ProjectMemberItem[]>(`/api/v1/projects/${projectId}/members`);
      setMembers(Array.isArray(mList) ? mList : []);
      if (isManager) {
        const cList = await apiRequest<GitHubCollaboratorItem[]>(`/api/v1/projects/${projectId}/github/collaborators`).catch(() => []);
        setCollaborators(Array.isArray(cList) ? cList : []);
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

  const handleChangeMemberRole = async (email: string, nextRole: Role) => {
    const isSelf = session?.email.toLowerCase() === email.toLowerCase();
    const msg = isSelf
      ? `Atenção: você está alterando seu PRÓPRIO cargo para ${nextRole}. Se houver outro Gestor, você perderá permissões administrativas neste projeto. Confirmar?`
      : `Confirmar alteração do cargo de ${email} para ${nextRole}?`;
    if (!window.confirm(msg)) return;
    setSubmitting(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/members`, {
        method: "POST",
        body: JSON.stringify({ email, role: nextRole }),
      });
      toast.success(`Papel de ${email} atualizado para ${nextRole}.`);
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
                    <Select value={m.role} disabled={submitting} onValueChange={(v) => void handleChangeMemberRole(m.email, v as Role)}>
                      <SelectTrigger className="h-8 w-36 text-xs"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="MANAGER">Gestor</SelectItem>
                        <SelectItem value="DEVELOPER">Desenvolvedor</SelectItem>
                        <SelectItem value="AUDITOR">Auditor</SelectItem>
                      </SelectContent>
                    </Select>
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
              {collaborators.map((c) => (
                <div key={c.login} className="flex items-center justify-between gap-3 rounded-lg border bg-background p-3">
                  <div className="flex min-w-0 items-center gap-2.5">
                    <div className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-secondary font-mono text-[11px] font-semibold">
                      {c.login.slice(0, 2).toUpperCase()}
                    </div>
                    <span className="truncate font-mono text-xs font-medium">@{c.login}</span>
                  </div>
                  <RoleBadge role={c.derived_role} />
                </div>
              ))}
            </div>
          )}
        </section>
      </div>
    </>
  );
}
