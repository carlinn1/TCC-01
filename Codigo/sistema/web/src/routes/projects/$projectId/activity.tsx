import { useCallback, useEffect, useRef, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { Activity, ExternalLink, Eye, GitCommit, GitPullRequest, PlayCircle, RefreshCw, Search, Tag } from "lucide-react";
import { toast } from "sonner";
import { ActivityDetailDialog, type ActivityDetailTarget } from "@/components/activity-detail-dialog";
import { EmptyState, PageHeader } from "@/components/common";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ApiError, apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import { safeExternalUrl } from "@/lib/security-headers";

export const Route = createFileRoute("/projects/$projectId/activity")({
  component: ActivityPage,
});

type ActivityItem = {
  id: string;
  type: "ISSUE" | "PR" | "COMMIT" | "CI";
  title: string;
  actor_login: string;
  task_id?: string;
  state?: string;
  html_url?: string;
  observed_at: string;
};

const typeLabels: Record<string, string> = {
  ALL: "Todos",
  ISSUE: "Issues",
  PR: "Pull Requests",
  COMMIT: "Commits",
  CI: "CI / Actions",
};

function TypeIcon({ type }: { type: string }) {
  if (type === "PR") return <GitPullRequest className="h-4 w-4 text-primary" />;
  if (type === "COMMIT") return <GitCommit className="h-4 w-4 text-success" />;
  if (type === "CI") return <PlayCircle className="h-4 w-4 text-warning" />;
  return <Tag className="h-4 w-4 text-muted-foreground" />;
}

function ActivityPage() {
  const { projectId } = Route.useParams();
  const { state } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);
  const canManualSync = project?.userRole === "MANAGER";
  const [items, setItems] = useState<ActivityItem[]>([]);
  const [typeFilter, setTypeFilter] = useState("ALL");
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(!isMockMode);
  const [syncing, setSyncing] = useState(false);
  const [cooldownSec, setCooldownSec] = useState(0);
  const [activeTarget, setActiveTarget] = useState<ActivityDetailTarget | null>(null);

  useEffect(() => {
    if (cooldownSec <= 0) return;
    const t = window.setTimeout(() => setCooldownSec((prev) => Math.max(0, prev - 1)), 1000);
    return () => window.clearTimeout(t);
  }, [cooldownSec]);

  const extractRef = (item: ActivityItem): string => {
    if (item.type === "ISSUE") {
      const m = item.title.match(/^#(\d+)/);
      return m?.[1] ?? "";
    }
    if (item.type === "PR") return item.id.replace(/^pr-/, "");
    if (item.type === "COMMIT") return item.id.replace(/^commit-/, "");
    return item.id.replace(/^ci-/, "").split("-")[0] ?? "";
  };

  // GF-02: keep active filters in a ref so background polling never resets them (stale closure fix).
  const filtersRef = useRef({ typeFilter: "ALL", query: "" });
  filtersRef.current = { typeFilter, query };
  const reqSeqRef = useRef(0);

  const loadActivity = useCallback(async (override?: { typeFilter: string; query: string }, background = false) => {
    if (isMockMode) return;
    const active = override ?? filtersRef.current;
    const qs = new URLSearchParams();
    if (active.typeFilter !== "ALL") qs.set("type", active.typeFilter);
    if (active.query.trim()) qs.set("q", active.query.trim());
    if (background) qs.set("background", "1");
    const seq = ++reqSeqRef.current;
    if (!background) setLoading(true);
    try {
      const res = await apiRequest<ActivityItem[]>(`/api/v1/projects/${projectId}/activity?${qs.toString()}`);
      if (seq === reqSeqRef.current) setItems(Array.isArray(res) ? res : []);
    } catch {
      if (seq === reqSeqRef.current && !background) setItems([]);
    } finally {
      if (seq === reqSeqRef.current && !background) setLoading(false);
    }
  }, [projectId]);

  const syncNow = useCallback(async () => {
    if (isMockMode || !canManualSync || cooldownSec > 0) return;
    setSyncing(true);
    try {
      const res = await apiRequest<{ synced_tasks?: number; synced_prs?: number; synced_commits?: number; sync_status?: string; message?: string }>(`/api/v1/projects/${projectId}/github/sync`, { method: "POST" });
      if (res.sync_status === "SYNCING") {
        toast.info(res.message ?? "Sincronização já em andamento.");
      } else {
        toast.success(`Sincronizado: ${res.synced_tasks ?? 0} issues, ${res.synced_prs ?? 0} PRs e ${res.synced_commits ?? 0} commits.`);
        setCooldownSec(10);
      }
      await loadActivity(filtersRef.current, true);
    } catch (err) {
      if (err instanceof ApiError && err.status === 429) {
        const wait = err.retryAfterSeconds ?? 10;
        setCooldownSec(wait);
        toast.info(`Aguarde ${wait}s antes de sincronizar novamente.`);
      } else {
        toast.error(err instanceof Error ? err.message : "Falha ao sincronizar com o GitHub.");
      }
    } finally {
      setSyncing(false);
    }
  }, [projectId, loadActivity, canManualSync, cooldownSec]);

  useEffect(() => {
    void loadActivity({ typeFilter, query }, false);
  }, [typeFilter, query, loadActivity]);

  useEffect(() => {
    if (isMockMode) return;
    const poll = () => {
      if (document.visibilityState === "visible") {
        void loadActivity(filtersRef.current, true);
      }
    };
    const timer = window.setInterval(poll, 30000);
    document.addEventListener("visibilitychange", poll);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [projectId, loadActivity]);

  return (
    <>
      <PageHeader
        eyebrow="Rastreabilidade"
        title="Atividade do repositório"
        description="Linha do tempo de issues, pull requests, commits sanitizados e execuções de CI. A autoria é restrita aos membros deste projeto e nunca é enviada à IA."
        actions={
          !isMockMode && canManualSync ? (
            <Button variant="outline" size="sm" disabled={syncing || cooldownSec > 0} onClick={() => void syncNow()}>
              <RefreshCw className={`h-3.5 w-3.5 ${syncing ? "animate-spin" : ""}`} />
              {syncing ? "Sincronizando…" : cooldownSec > 0 ? `Aguarde ${cooldownSec}s` : "Sincronizar GitHub"}
            </Button>
          ) : undefined
        }
      />

      <div className="mb-5 flex min-w-0 flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-center">
        <div className="flex flex-wrap gap-1 rounded-lg border bg-card p-1">
          {Object.entries(typeLabels).map(([key, label]) => (
            <Button key={key} size="sm" className="h-8 flex-1 px-2.5 text-xs sm:flex-none" variant={typeFilter === key ? "default" : "ghost"} onClick={() => setTypeFilter(key)}>
              {label}
            </Button>
          ))}
        </div>
        <div className="relative w-full min-w-0 flex-1 sm:max-w-72">
          <Search className="pointer-events-none absolute left-3 top-3 h-4 w-4 text-muted-foreground sm:top-2.5" />
          <Input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Buscar por título, @login ou status…" className="h-10 w-full min-w-0 pl-9 text-base sm:h-9 sm:text-sm" />
        </div>
      </div>

      <Card className="overflow-hidden">
        {loading ? (
          <div className="p-8 text-center text-xs text-muted-foreground">Carregando linha do tempo…</div>
        ) : items.length === 0 ? (
          <EmptyState icon={<Activity className="h-5 w-5" />} title="Nenhuma atividade encontrada" description="Sincronize o repositório GitHub ou ajuste os filtros acima para visualizar eventos recentes." />
        ) : (
          <div className="divide-y">
            {items.map((item) => (
              <div key={item.id} className="flex min-w-0 flex-col gap-3 p-4 hover:bg-muted/35 sm:flex-row sm:items-start">
                <div className="flex min-w-0 flex-1 items-start gap-3">
                  <div className="mt-0.5 grid h-8 w-8 shrink-0 place-items-center rounded-lg border bg-background">
                    <TypeIcon type={item.type} />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] font-semibold">{item.type}</span>
                      {item.state && <span className="rounded border px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">{item.state}</span>}
                    </div>
                    <div className="mt-1 break-words text-sm font-medium leading-snug">{item.title}</div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                      {item.actor_login && <span className="break-all font-mono">@{item.actor_login}</span>}
                      <span>{new Date(item.observed_at).toLocaleString("pt-BR")}</span>
                    </div>
                  </div>
                </div>
                <div className="flex w-full shrink-0 items-center justify-end gap-2 sm:w-auto">
                  {extractRef(item) && (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-9 flex-1 gap-1 px-2.5 text-xs sm:h-7 sm:flex-none sm:px-2 sm:text-[11px]"
                      onClick={() => setActiveTarget({ type: item.type, ref: extractRef(item), title: item.title })}
                    >
                      <Eye className="h-3.5 w-3.5 sm:h-3 sm:w-3" /> Ler
                    </Button>
                  )}
                  {(() => {
                    const safeUrl = safeExternalUrl(item.html_url);
                    return safeUrl ? (
                      <a href={safeUrl} target="_blank" rel="noopener noreferrer" className="inline-flex h-9 flex-1 items-center justify-center gap-1 rounded-md border px-2.5 text-xs text-muted-foreground hover:text-foreground sm:h-7 sm:flex-none sm:px-2 sm:text-[11px]">
                        GitHub <ExternalLink className="h-3.5 w-3.5 sm:h-3 sm:w-3" />
                      </a>
                    ) : null;
                  })()}
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>
      <ActivityDetailDialog projectId={projectId} target={activeTarget} onClose={() => setActiveTarget(null)} />
    </>
  );
}
