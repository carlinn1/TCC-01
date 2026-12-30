import { useEffect, useId, useState, type ChangeEvent, type FormEvent } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { Camera, CheckCircle2, Download, Github, Link2, RefreshCw, Save, User } from "lucide-react";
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
      { name: "description", content: "Gerencie nome, foto de perfil e conta GitHub." },
    ],
  }),
  component: ProfilePage,
});

const ALLOWED_MIMES = new Set(["image/png", "image/jpeg", "image/webp"]);
const MAX_AVATAR_BYTES = 1024 * 1024;

function ProfilePage() {
  const { session, updateProfile, syncGitHubName, startOAuth, refreshProjects } = useDemo();
  const navigate = useNavigate();
  const [name, setName] = useState(session?.name ?? "");
  const [githubUsername, setGithubUsername] = useState(session?.githubUsername ?? "");
  const [avatarPreview, setAvatarPreview] = useState<string | undefined>(session?.avatarDataUrl);
  const [nameDirty, setNameDirty] = useState(false);
  const [avatarDirty, setAvatarDirty] = useState(false);
  const [syncedUserKey, setSyncedUserKey] = useState<string | undefined>(session?.email);
  const [saving, setSaving] = useState(false);
  const [syncingName, setSyncingName] = useState(false);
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
    if (!session) return;
    const userChanged = syncedUserKey !== session.email;
    if (userChanged) {
      setSyncedUserKey(session.email);
      setName(session.name ?? "");
      setGithubUsername(session.githubUsername ?? "");
      setAvatarPreview(session.avatarDataUrl);
      setNameDirty(false);
      setAvatarDirty(false);
      return;
    }
    if (!nameDirty) {
      setName(session.name ?? "");
      setGithubUsername(session.githubUsername ?? "");
    }
    if (!avatarDirty && session.avatarDataUrl !== undefined) {
      setAvatarPreview(session.avatarDataUrl);
    }
  }, [session, syncedUserKey, nameDirty, avatarDirty]);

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
      if (typeof reader.result === "string") {
        setAvatarPreview(reader.result);
        setAvatarDirty(true);
      }
    };
    reader.readAsDataURL(file);
  };

  const handleSyncGitHubName = async () => {
    setSyncingName(true);
    try {
      const synced = await syncGitHubName();
      setName(synced);
      setNameDirty(false);
      toast.success("Nome atualizado a partir do perfil público do GitHub.");
    } catch (error) {
      showError(error);
    } finally {
      setSyncingName(false);
    }
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setSaving(true);
    try {
      const savedName = await updateProfile({
        name: name.trim(),
        githubUsername: session?.githubConnected ? (session.githubUsername ?? "") : githubUsername.trim(),
        ...(avatarDirty ? { avatarDataUrl: avatarPreview } : {}),
      });
      setName(savedName);
      setNameDirty(false);
      setAvatarDirty(false);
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
      <div className="mx-auto w-full min-w-0 max-w-2xl px-0 py-2 sm:px-6 sm:py-6">
        <PageHeader eyebrow="Conta & Identidade" title="Meu Perfil" description="Atualize sua foto, nome de exibição e conexão com o GitHub." />
        <form onSubmit={handleSubmit} className="min-w-0 space-y-6 rounded-xl border bg-card p-4 sm:p-6">
          <div className="flex flex-col items-start gap-4 sm:flex-row sm:items-center sm:gap-5">
            <div className="relative h-20 w-20 shrink-0 overflow-hidden rounded-full border bg-secondary">
              {avatarPreview ? (
                <img src={avatarPreview} alt="Foto de perfil" className="h-full w-full object-cover" />
              ) : (
                <div className="grid h-full w-full place-items-center text-lg font-semibold text-muted-foreground">{initials}</div>
              )}
            </div>
            <div className="min-w-0 flex-1 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 break-all text-sm font-semibold">{session?.email}</span>
                {session && <RoleBadge role={session.role} />}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Label htmlFor={`${id}-avatar`} className="inline-flex min-h-10 cursor-pointer items-center gap-2 rounded-lg border bg-background px-3 py-1.5 text-xs font-medium hover:bg-secondary sm:min-h-8">
                  <Camera className="h-3.5 w-3.5 shrink-0" />Alterar foto (PNG/JPG/WebP ≤ 1 MB)
                </Label>
                <input id={`${id}-avatar`} type="file" accept="image/png,image/jpeg,image/webp" className="hidden" onChange={handleFileChange} />
                {avatarPreview && (
                  <Button type="button" variant="ghost" size="sm" onClick={() => { setAvatarPreview(""); setAvatarDirty(true); }}>Remover foto</Button>
                )}
              </div>
            </div>
          </div>

          <div className="grid gap-4 sm:grid-cols-2">
            <div className="min-w-0 space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <Label htmlFor={`${id}-name`} className="flex items-center gap-1.5"><User className="h-3.5 w-3.5 shrink-0" />Nome completo</Label>
                {!isMockMode && session?.githubConnected && (
                  <button
                    type="button"
                    disabled={syncingName}
                    onClick={() => void handleSyncGitHubName()}
                    className="text-[11px] font-medium text-primary hover:underline disabled:opacity-50"
                  >
                    {syncingName ? "Sincronizando…" : "Usar nome do GitHub"}
                  </button>
                )}
              </div>
              <Input
                id={`${id}-name`}
                value={name}
                onChange={(e) => { setName(e.target.value); setNameDirty(true); }}
                required
                maxLength={120}
                className="min-w-0 text-base sm:text-sm"
              />
            </div>
            <div className="min-w-0 space-y-2">
              <Label htmlFor={`${id}-github`} className="flex items-center gap-1.5"><Github className="h-3.5 w-3.5 shrink-0" />Usuário GitHub</Label>
              <Input
                id={`${id}-github`}
                value={session?.githubConnected ? (session.githubUsername ?? "") : githubUsername}
                onChange={(e) => { setGithubUsername(e.target.value); setNameDirty(true); }}
                disabled={Boolean(session?.githubConnected)}
                placeholder="ex: carlinn1"
                maxLength={39}
                className="min-w-0 text-base sm:text-sm"
              />
            </div>
          </div>

          <div className="flex justify-end">
            <Button type="submit" disabled={saving} className="h-11 w-full sm:h-9 sm:w-auto">
              <Save className="h-4 w-4" />{saving ? "Salvando…" : "Salvar alterações"}
            </Button>
          </div>

          {!isMockMode && (
            <div className="min-w-0 rounded-xl border bg-secondary/40 p-3.5 sm:p-4">
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0 space-y-1">
                  <div className="flex items-center gap-2 text-xs font-semibold">
                    <Github className="h-4 w-4 shrink-0" />
                    Conexão com GitHub (OAuth 2.0)
                  </div>
                  {session?.githubConnected ? (
                    <p className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-success">
                      <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                      <span>Conectado como</span>
                      <strong className="break-all font-mono">@{session.githubUsername}</strong>
                      <span>— pronto para importar repositórios.</span>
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
                  className="h-10 w-full shrink-0 sm:h-8 sm:w-auto"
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
                <div className="mt-4 min-w-0 space-y-3 border-t pt-4">
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                    <span className="text-xs font-medium">Seus repositórios no GitHub ({repos.length})</span>
                    <div className="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-row sm:items-center">
                      <Input
                        name="github-repo-filter"
                        autoComplete="off"
                        value={repoFilter}
                        onChange={(e) => setRepoFilter(e.target.value)}
                        placeholder="Filtrar repositório…"
                        className="h-10 w-full min-w-0 text-base sm:h-8 sm:w-44 sm:text-xs"
                      />
                      <Button type="button" variant="outline" size="sm" className="h-10 w-full shrink-0 sm:h-8 sm:w-auto" disabled={loadingRepos} onClick={() => void loadGitHubRepos()}>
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
                    <div className="max-h-72 min-w-0 space-y-2 overflow-y-auto overflow-x-hidden pr-0.5">
                      {repos
                        .filter((r) => r.full_name.toLowerCase().includes(repoFilter.trim().toLowerCase()))
                        .map((repo) => (
                          <div key={repo.id} className="flex min-w-0 flex-col gap-3 rounded-lg border bg-card p-3 sm:flex-row sm:items-center sm:justify-between">
                            <div className="min-w-0 flex-1">
                              <div className="break-words font-mono text-xs font-semibold">{repo.full_name}</div>
                              {repo.description && <p className="mt-1 break-words text-[11px] leading-relaxed text-muted-foreground">{repo.description}</p>}
                            </div>
                            <div className="flex w-full shrink-0 flex-wrap items-center justify-between gap-2 sm:w-auto sm:justify-end">
                              <RoleBadge role={repo.derived_role} />
                              <Button
                                type="button"
                                size="sm"
                                className="h-10 w-full sm:h-8 sm:w-auto"
                                disabled={importingRepo !== null}
                                onClick={() => void handleImportRepo(repo)}
                              >
                                <Download className="h-3.5 w-3.5" />
                                {importingRepo === repo.full_name ? "Importando…" : "Autorizar e importar"}
                              </Button>
                            </div>
                          </div>
                        ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </form>
      </div>
    </AppShell>
  );
}
