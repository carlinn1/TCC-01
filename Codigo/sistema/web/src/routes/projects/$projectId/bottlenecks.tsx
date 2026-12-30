import { useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { AlertTriangle, Clock, UserX } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/common";
import { Card } from "@/components/ui/card";
import { apiRequest, isMockMode } from "@/lib/api-client";

export const Route = createFileRoute("/projects/$projectId/bottlenecks")({
  component: BottlenecksPage,
});

type BottlenecksResp = {
  stalled_prs: { number: number; title: string; author_login: string; updated_at: string }[];
  unassigned_tasks: { id: string; external_key: string; title_sanitized: string; status: string }[];
  overload_alerts: { login: string; active_tasks: number; level: string }[];
};

function BottlenecksPage() {
  const { projectId } = Route.useParams();
  const [data, setData] = useState<BottlenecksResp>({ stalled_prs: [], unassigned_tasks: [], overload_alerts: [] });
  const [loading, setLoading] = useState(!isMockMode);

  useEffect(() => {
    if (isMockMode) return;
    setLoading(true);
    apiRequest<BottlenecksResp>(`/api/v1/projects/${projectId}/bottlenecks`)
      .then((res) => setData(res))
      .catch(() => setData({ stalled_prs: [], unassigned_tasks: [], overload_alerts: [] }))
      .finally(() => setLoading(false));
  }, [projectId]);

  const empty = data.stalled_prs.length === 0 && data.unassigned_tasks.length === 0 && data.overload_alerts.length === 0;

  return (
    <>
      <PageHeader
        eyebrow="Diagnóstico qualitativo"
        title="Gargalos do fluxo"
        description="PRs parados em revisão há mais de 72 horas, tarefas ativas sem responsável e alertas qualitativos de carga (sem ranking de produtividade por commits)."
      />
      {loading ? (
        <Card className="p-8 text-center text-xs text-muted-foreground">Analisando gargalos…</Card>
      ) : empty ? (
        <Card>
          <EmptyState icon={<AlertTriangle className="h-5 w-5" />} title="Nenhum gargalo crítico detectado" description="O fluxo atual não apresenta PRs parados há mais de 72h nem sobrecarga elevada." />
        </Card>
      ) : (
        <div className="grid gap-6 lg:grid-cols-3">
          <Card className="min-w-0 p-4">
            <div className="mb-3 flex items-center gap-2 text-xs font-semibold"><Clock className="h-4 w-4 shrink-0 text-warning" />PRs parados em revisão ({data.stalled_prs.length})</div>
            <div className="space-y-2">
              {data.stalled_prs.map((pr) => (
                <div key={pr.number} className="min-w-0 rounded-md border p-2.5 text-xs">
                  <div className="break-words font-medium">#{pr.number} {pr.title}</div>
                  <div className="mt-1 break-all font-mono text-[10px] text-muted-foreground">@{pr.author_login}</div>
                </div>
              ))}
            </div>
          </Card>
          <Card className="min-w-0 p-4">
            <div className="mb-3 flex items-center gap-2 text-xs font-semibold"><UserX className="h-4 w-4 shrink-0 text-destructive" />Tarefas sem responsável ({data.unassigned_tasks.length})</div>
            <div className="space-y-2">
              {data.unassigned_tasks.map((t) => (
                <div key={t.id} className="min-w-0 rounded-md border p-2.5 text-xs">
                  <div className="break-words font-medium">{t.external_key} {t.title_sanitized}</div>
                  <div className="mt-1 font-mono text-[10px] text-muted-foreground">{t.status}</div>
                </div>
              ))}
            </div>
          </Card>
          <Card className="min-w-0 p-4">
            <div className="mb-3 flex items-center gap-2 text-xs font-semibold"><AlertTriangle className="h-4 w-4 shrink-0 text-warning" />Carga elevada ({data.overload_alerts.length})</div>
            <div className="space-y-2">
              {data.overload_alerts.map((al) => (
                <div key={al.login} className="min-w-0 rounded-md border p-2.5 text-xs">
                  <div className="break-all font-mono font-medium">@{al.login}</div>
                  <div className="mt-1 text-[11px] text-muted-foreground">{al.active_tasks} tarefas ativas simultâneas</div>
                </div>
              ))}
            </div>
          </Card>
        </div>
      )}
    </>
  );
}
