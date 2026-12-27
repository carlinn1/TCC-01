import { useEffect, useId, useState, type ChangeEvent, type FormEvent } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { Camera, CheckCircle2, Download, Github, KeyRound, Link2, RefreshCw, Save, User } from "lucide-react";
import { toast } from "sonner";
import { AppShell } from "@/components/app-shell";
import { PageHeader, RoleBadge, showError } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";

interface GitHubRepoItem {
  id: number;
  owner: string;
  name: string;
  full_name: string;
  description: string;
  private: boolean;
  derived_role: Role;
}

export const Route = createFileRoute("/profile")({
  head: () => ({
    meta: [
      { title: "Meu Perfil · Tática" },
      { name: "description", content: "Gerencie nome, foto de perfil, conta GitHub e senha." },
    ],
  }),
  component: ProfilePage,
});

const ALLOWED_MIMES = new Set(["image/png", "image/jpeg", "image/webp"]);
const MAX_AVATAR_BYTES = 1024 * 1024;

function ProfilePage() {
  const { session, updateProfile, startOAuth, refreshProjects } = useDemo();
  const navigate = useNavigate();
  const [name, setName] = useState(session?.name ?? "");
  const [githubUsername, setGithubUsername] = useState(session?.githubUsername ?? "");
  const [avatarPreview, setAvatarPreview] = useState<string | undefined>(session?.avatarDataUrl);
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [saving, setSaving] = useState(false);
  const [connectingGitHub, setConnectingGitHub] = useState(false);
  const [repos, setRepos] = useState<GitHubRepoItem[]>([]);
  const [loadingRepos, setLoadingRepos] = useState(false);
  const [repoFilter, setRepoFilter] = useState("");
  const [importingRepo, setImportingRepo] = useState<string | null>(null);
  const id = useId();

  const loadGitHubRepos = async () => {
    if (isMockMode || !session?.githubConnected) return;
    setLoadingRepos(true);
    try {
      const list = await apiRequest<GitHubRepoItem[]>("/api/v1/github/repositories");
      setRepos(Array.isArray(list) ? list : []);
    } catch (error) {
      showError(error);
    } finally {
      setLoadingRepos(false);
    }
  };

  useEffect(() => {
    if (session?.avatarDataUrl !== undefined) {
      setAvatarPreview(session.avatarDataUrl);
    }
  }, [session?.avatarDataUrl]);

  useEffect(() => {
    if (!isMockMode && session?.githubConnected) {
      void loadGitHubRepos();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session?.githubConnected]);

  const handleImportRepo = async (repo: GitHubRepoItem) => {
    setImportingRepo(repo.full_name);
    try {
      const res = await apiRequest<{ project: { id: string }; derived_role: Role; imported_tasks: number }>("/api/v1/github/repositories/import", {
        method: "POST",
        body: JSON.stringify({ repo_owner: repo.owner, repo_name: repo.name, target_days: 30 }),
      });
      await refreshProjects();
      toast.success(`${repo.full_name} importado como ${res.derived_role} (${res.imported_tasks} issues).`);
      void navigate({ to: "/projects" });
    } catch (error) {
      showError(error);
    } finally {
      setImportingRepo(null);
    }
  };

  const handleFileChange = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    if (!file) return;
    if (!ALLOWED_MIMES.has(file.type)) {
      toast.error("Formato inválido. Use apenas PNG, JPEG ou WebP.");
      return;
    }
    if (file.size > MAX_AVATAR_BYTES) {
      toast.error("A imagem deve ter no máximo 1 MB.");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") setAvatarPreview(reader.result);
    };
    reader.readAsDataURL(file);
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setSaving(true);
    try {
      await updateProfile({
        name: name.trim(),
        githubUsername: githubUsername.trim(),
        avatarDataUrl: avatarPreview,
        currentPassword: currentPassword || undefined,
        newPassword: newPassword || undefined,
      });
      setCurrentPassword("");
      setNewPassword("");
      toast.success("Perfil atualizado com sucesso.");
    } catch (error) {
      showError(error);
    } finally {
      setSaving(false);
    }
  };

  const initials = (session?.name ?? "U").split(" ").map((p) => p[0]).join("").slice(0, 2).toUpperCase();

  return (
    <AppShell>
      <div className="mx-auto max-w-2xl px-4 py-6 sm:px-6">
        <PageHeader eyebrow="Conta & Identidade" title="Meu Perfil" description="Atualize sua foto, nome de exibição, usuário GitHub e credenciais de acesso." />
        <form onSubmit={handleSubmit} className="space-y-6 rounded-xl border bg-card p-6">
          <div className="flex flex-col items-start gap-5 sm:flex-row sm:items-center">
            <div className="relative h-20 w-20 shrink-0 overflow-hidden rounded-full border bg-secondary">
              {avatarPreview ? (
                <img src={avatarPreview} alt="Foto de perfil" className="h-full w-full object-cover" />
              ) : (
                <div className="grid h-full w-full place-items-center text-lg font-semibold text-muted-foreground">{initials}</div>
              )}
            </div>
            <div className="flex-1 space-y-2">
              <div className="flex items-center gap-2">
                <span className="text-sm font-semibold">{session?.email}</span>
                {session && <RoleBadge role={session.role} />}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Label htmlFor={`${id}-avatar`} className="inline-flex cursor-pointer items-center gap-2 rounded-lg border bg-background px-3 py-1.5 text-xs font-medium hover:bg-secondary">
                  <Camera className="h-3.5 w-3.5" />Alterar foto (PNG/JPG/WebP ≤ 1 MB)
                </Label>
                <input id={`${id}-avatar`} type="file" accept="image/png,image/jpeg,image/webp" className="hidden" onChange={handleFileChange} />
                {avatarPreview && (
                  <Button type="button" variant="ghost" size="sm" onClick={() => setAvatarPreview("")}>Remover foto</Button>
                )}
              </div>
            </div>
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor={`${id}-name`} className="flex items-center gap-1.5"><User className="h-3.5 w-3.5" />Nome completo</Label>
              <Input id={`${id}-name`} value={name} onChange={(e) => setName(e.target.value)} required maxLength={120} />
            </div>
            <div className="space-y-2">
              <Label htmlFor={`${id}-github`} className="flex items-center gap-1.5"><Github className="h-3.5 w-3.5" />Usuário GitHub</Label>
              <Input
                id={`${id}-github`}
                value={session?.githubConnected ? (session.githubUsername ?? "") : githubUsername}
                onChange={(e) => setGithubUsername(e.target.value)}
                disabled={Boolean(session?.githubConnected)}
                placeholder="ex: carlinn1"
                maxLength={39}
              />
            </div>
          </div>

          {!isMockMode && (
            <div className="rounded-xl border bg-secondary/40 p-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="space-y-1">
                  <div className="flex items-center gap-2 text-xs font-semibold">
                    <Github className="h-4 w-4" />
                    Conexão com GitHub (OAuth 2.0)
                  </div>
                  {session?.githubConnected ? (
                    <p className="flex items-center gap-1.5 text-xs text-success">
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      Conectado como <strong className="font-mono">@{session.githubUsername}</strong> — pronto para importar repositórios.
                    </p>
                  ) : (
                    <p className="text-xs text-muted-foreground">
                      Conecte sua conta GitHub para listar seus repositórios e autorizar quais projetos o sistema poderá sincronizar.
                    </p>
                  )}
                </div>
                <Button
                  type="button"
                  variant={session?.githubConnected ? "outline" : "default"}
                  size="sm"
                  disabled={connectingGitHub}
                  onClick={() => {
                    setConnectingGitHub(true);
                    void startOAuth("github", "connect").catch((err) => {
                      showError(err);
                      setConnectingGitHub(false);
                    });
                  }}
                >
                  <Link2 className="h-3.5 w-3.5" />
                  {connectingGitHub ? "Redirecionando…" : session?.githubConnected ? "Reconectar GitHub" : "Conectar conta GitHub"}
                </Button>
              </div>
              {session?.githubConnected && (
                <div className="mt-4 space-y-3 border-t pt-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-xs font-medium">Seus repositórios no GitHub ({repos.length})</span>
                    <div className="flex items-center gap-2">
                      <Input
                        name="github-repo-filter"
                        autoComplete="off"
                        value={repoFilter}
                        onChange={(e) => setRepoFilter(e.target.value)}
                        placeholder="Filtrar repositório…"
                        className="h-8 w-44 text-xs"
                      />
                      <Button type="button" variant="outline" size="sm" disabled={loadingRepos} onClick={() => void loadGitHubRepos()}>
                        <RefreshCw className={`h-3.5 w-3.5 ${loadingRepos ? "animate-spin" : ""}`} />
                        Atualizar
                      </Button>
                    </div>
                  </div>
                  {loadingRepos ? (
                    <p className="text-xs text-muted-foreground">Carregando repositórios do GitHub…</p>
                  ) : repos.length === 0 ? (
                    <p className="text-xs text-muted-foreground">Nenhum repositório encontrado para esta conta GitHub.</p>
                  ) : (
                    <div className="max-h-64 space-y-2 overflow-y-auto pr-1">
                      {repos
                        .filter((r) => r.full_name.toLowerCase().includes(repoFilter.trim().toLowerCase()))
                        .map((repo) => (
                          <div key={repo.id} className="flex items-center justify-between gap-3 rounded-lg border bg-card p-3">
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-2">
                                <span className="truncate font-mono text-xs font-semibold">{repo.full_name}</span>
                                <RoleBadge role={repo.derived_role} />
                              </div>
                              {repo.description && <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{repo.description}</p>}
                            </div>
                            <Button
                              type="button"
                              size="sm"
                              disabled={importingRepo !== null}
                              onClick={() => void handleImportRepo(repo)}
                            >
                              <Download className="h-3.5 w-3.5" />
                              {importingRepo === repo.full_name ? "Importando…" : "Autorizar e importar"}
                            </Button>
                          </div>
                        ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          <div className="border-t pt-5">
            <div className="mb-3 flex items-center gap-1.5 text-xs font-semibold text-muted-foreground"><KeyRound className="h-3.5 w-3.5" />Alterar senha (opcional)</div>
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="space-y-2">
                <Label htmlFor={`${id}-curr-pass`}>Senha atual</Label>
                <Input id={`${id}-curr-pass`} type="password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} autoComplete="current-password" />
              </div>
              <div className="space-y-2">
                <Label htmlFor={`${id}-new-pass`}>Nova senha (8–72 bytes)</Label>
                <Input id={`${id}-new-pass`} type="password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} autoComplete="new-password" />
              </div>
            </div>
          </div>

          <div className="flex justify-end">
            <Button type="submit" disabled={saving}><Save className="h-4 w-4" />{saving ? "Salvando…" : "Salvar alterações"}</Button>
          </div>
        </form>
      </div>
    </AppShell>
  );
}
