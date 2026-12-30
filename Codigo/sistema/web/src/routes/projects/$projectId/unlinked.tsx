import { useCallback, useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { ExternalLink, Eye, GitCommit, GitPullRequest, Link2 } from "lucide-react";
import { toast } from "sonner";
import { ActivityDetailDialog, type ActivityDetailTarget } from "@/components/activity-detail-dialog";
import { EmptyState, PageHeader } from "@/components/common";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { safeExternalUrl } from "@/lib/security-headers";
import { useDemo } from "@/lib/demo-store";

export const Route = createFileRoute("/projects/$projectId/unlinked")({
  component: UnlinkedPage,
});

type UnlinkedPR = { number: number; title: string; state: string; author_login: string; html_url: string };
type UnlinkedCommit = { sha: string; message_sanitized: string; author_login: string; branch: string; html_url: string };

function UnlinkedPage() {
  const { projectId } = Route.useParams();
  const { state } = useDemo();
  const project = state.projects.find((p) => p.id === projectId);
  const canManage = project?.userRole === "MANAGER";
  const tasks = state.tasks.filter((t) => t.projectId === projectId);

  const [prs, setPRs] = useState<UnlinkedPR[]>([]);
  const [commits, setCommits] = useState<UnlinkedCommit[]>([]);
  const [selectedTask, setSelectedTask] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(!isMockMode);
  const [activeTarget, setActiveTarget] = useState<ActivityDetailTarget | null>(null);

  const load = useCallback(async () => {
    if (isMockMode) return;
    setLoading(true);
    try {
      const res = await apiRequest<{ pull_requests: UnlinkedPR[]; commits: UnlinkedCommit[] }>(`/api/v1/projects/${projectId}/unlinked`);
      setPRs(res.pull_requests ?? []);
      setCommits(res.commits ?? []);
    } catch {
      setPRs([]);
      setCommits([]);
    } finally {
      setLoading(false);
    }
  }, [projectId]);

  useEffect(() => { void load(); }, [load]);

  async function linkItem(kind: "pr" | "commit", ref: string) {
    const taskId = selectedTask[`${kind}:${ref}`] ?? "";
    if (!taskId) {
      toast.error("Selecione uma tarefa antes de vincular.");
      return;
    }
    try {
      await apiRequest(`/api/v1/projects/${projectId}/unlinked/link`, {
        method: "POST",
        body: JSON.stringify({ kind, ref, task_id: taskId }),
      });
      toast.success("Vínculo criado com sucesso.");
      await load();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Falha ao vincular item.");
    }
  }

  return (
    <>
      <PageHeader
        eyebrow="Higiene de rastreabilidade"
        title="Sem vínculo"
        description="Pull requests e commits que ainda não pertencem a nenhuma tarefa da WBS (#N)."
      />
      {loading ? (
        <Card className="p-8 text-center text-xs text-muted-foreground">Carregando itens sem vínculo…</Card>
      ) : prs.length === 0 && commits.length === 0 ? (
        <Card>
          <EmptyState icon={<Link2 className="h-5 w-5" />} title="Tudo vinculado" description="Não há pull requests ou commits órfãos pendentes neste projeto." />
        </Card>
      ) : (
        <div className="space-y-6">
          {prs.length > 0 && (
            <Card className="overflow-hidden">
              <div className="border-b px-4 py-3 text-xs font-semibold">Pull Requests sem tarefa ({prs.length})</div>
              <div className="divide-y">
                {prs.map((pr) => {
                  const key = `pr:${pr.number}`;
                  return (
                    <div key={pr.number} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center">
                      <div className="flex min-w-0 flex-1 items-start gap-2.5">
                        <GitPullRequest className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
                        <div className="min-w-0 flex-1">
                          <div className="break-words text-sm font-medium sm:truncate">#{pr.number} {pr.title}</div>
                          <div className="font-mono text-[11px] text-muted-foreground break-all sm:truncate">@{pr.author_login || "desconhecido"} · {pr.state}</div>
                        </div>
                      </div>
                      <div className="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-row sm:items-center">
                        {canManage && tasks.length > 0 && (
                          <div className="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-row sm:items-center">
                            <select
                              aria-label={`Selecionar tarefa para PR #${pr.number}`}
                              className="h-10 w-full min-w-0 rounded-md border bg-background px-2.5 text-base sm:h-8 sm:w-52 sm:text-xs"
                              value={selectedTask[key] ?? ""}
                              onChange={(e) => setSelectedTask((prev) => ({ ...prev, [key]: e.target.value }))}
                            >
                              <option value="">Escolher tarefa…</option>
                              {tasks.map((t) => <option key={t.id} value={t.id}>{t.externalKey} {t.titleSanitized}</option>)}
                            </select>
                            <Button size="sm" className="h-10 w-full shrink-0 sm:h-8 sm:w-auto" onClick={() => void linkItem("pr", String(pr.number))}>Vincular</Button>
                          </div>
                        )}
                        <div className="flex items-center justify-end gap-2">
                          <Button type="button" variant="ghost" size="icon-sm" className="h-10 w-10 sm:h-8 sm:w-8" aria-label="Ler conteúdo" title="Ler dentro do Tática" onClick={() => setActiveTarget({ type: "PR", ref: String(pr.number), title: `PR #${pr.number} ${pr.title}` })}><Eye className="h-4 w-4 sm:h-3.5 sm:w-3.5" /></Button>
                          {(() => {
                            const safeUrl = safeExternalUrl(pr.html_url);
                            return safeUrl ? <a href={safeUrl} target="_blank" rel="noopener noreferrer" aria-label="Abrir no GitHub" className="inline-flex h-10 w-10 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground sm:h-8 sm:w-8"><ExternalLink className="h-4 w-4 sm:h-3.5 sm:w-3.5" /></a> : null;
                          })()}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </Card>
          )}
          {commits.length > 0 && (
            <Card className="overflow-hidden">
              <div className="border-b px-4 py-3 text-xs font-semibold">Commits sem tarefa ({commits.length})</div>
              <div className="divide-y">
                {commits.map((cm) => {
                  const key = `commit:${cm.sha}`;
                  return (
                    <div key={cm.sha} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center">
                      <div className="flex min-w-0 flex-1 items-start gap-2.5">
                        <GitCommit className="mt-0.5 h-4 w-4 shrink-0 text-success" />
                        <div className="min-w-0 flex-1">
                          <div className="break-words text-sm font-medium sm:truncate">{cm.message_sanitized}</div>
                          <div className="font-mono text-[11px] text-muted-foreground break-all sm:truncate">{cm.sha.slice(0, 7)} · @{cm.author_login || "desconhecido"} · {cm.branch}</div>
                        </div>
                      </div>
                      <div className="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-row sm:items-center">
                        {canManage && tasks.length > 0 && (
                          <div className="flex w-full min-w-0 flex-col gap-2 sm:w-auto sm:flex-row sm:items-center">
                            <select
                              aria-label={`Selecionar tarefa para commit ${cm.sha.slice(0, 7)}`}
                              className="h-10 w-full min-w-0 rounded-md border bg-background px-2.5 text-base sm:h-8 sm:w-52 sm:text-xs"
                              value={selectedTask[key] ?? ""}
                              onChange={(e) => setSelectedTask((prev) => ({ ...prev, [key]: e.target.value }))}
                            >
                              <option value="">Escolher tarefa…</option>
                              {tasks.map((t) => <option key={t.id} value={t.id}>{t.externalKey} {t.titleSanitized}</option>)}
                            </select>
                            <Button size="sm" className="h-10 w-full shrink-0 sm:h-8 sm:w-auto" onClick={() => void linkItem("commit", cm.sha)}>Vincular</Button>
                          </div>
                        )}
                        <div className="flex items-center justify-end gap-2">
                          <Button type="button" variant="ghost" size="icon-sm" className="h-10 w-10 sm:h-8 sm:w-8" aria-label="Ler commit" title="Ler dentro do Tática" onClick={() => setActiveTarget({ type: "COMMIT", ref: cm.sha, title: cm.message_sanitized })}><Eye className="h-4 w-4 sm:h-3.5 sm:w-3.5" /></Button>
                          {(() => {
                            const safeUrl = safeExternalUrl(cm.html_url);
                            return safeUrl ? <a href={safeUrl} target="_blank" rel="noopener noreferrer" aria-label="Abrir no GitHub" className="inline-flex h-10 w-10 items-center justify-center rounded-md text-muted-foreground hover:bg-secondary hover:text-foreground sm:h-8 sm:w-8"><ExternalLink className="h-4 w-4 sm:h-3.5 sm:w-3.5" /></a> : null;
                          })()}
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </Card>
          )}
        </div>
      )}
      <ActivityDetailDialog projectId={projectId} target={activeTarget} onClose={() => setActiveTarget(null)} />
    </>
  );
}
