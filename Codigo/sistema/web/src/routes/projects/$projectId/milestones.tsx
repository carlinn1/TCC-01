import { useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { Flag } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/common";
import { Card } from "@/components/ui/card";
import { apiRequest, isMockMode } from "@/lib/api-client";

export const Route = createFileRoute("/projects/$projectId/milestones")({
  component: MilestonesPage,
});

type MilestoneGroup = {
  name: string;
  total_tasks: number;
  done_tasks: number;
  needs_estimate: number;
  tasks: { id: string; external_key: string; title_sanitized: string; status: string }[];
};

function MilestonesPage() {
  const { projectId } = Route.useParams();
  const [groups, setGroups] = useState<MilestoneGroup[]>([]);
  const [loading, setLoading] = useState(!isMockMode);

  useEffect(() => {
    if (isMockMode) return;
    setLoading(true);
    apiRequest<MilestoneGroup[]>(`/api/v1/projects/${projectId}/milestones`)
      .then((res) => setGroups(Array.isArray(res) ? res : []))
      .catch(() => setGroups([]))
      .finally(() => setLoading(false));
  }, [projectId]);

  return (
    <>
      <PageHeader
        eyebrow="Entregas"
        title="Marcos (Milestones)"
        description="Agrupamento das tarefas por marco ou release do GitHub com contagem de conclusão e pendências de estimativa."
      />
      {loading ? (
        <Card className="p-8 text-center text-xs text-muted-foreground">Carregando marcos…</Card>
      ) : groups.length === 0 ? (
        <Card>
          <EmptyState icon={<Flag className="h-5 w-5" />} title="Nenhum marco encontrado" description="Importe issues com milestones configuradas no GitHub para acompanhá-las aqui." />
        </Card>
      ) : (
        <div className="space-y-4">
          {groups.map((g) => {
            const pct = g.total_tasks > 0 ? Math.round((g.done_tasks / g.total_tasks) * 100) : 0;
            return (
              <Card key={g.name} className="p-5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="text-sm font-semibold">{g.name}</div>
                  <div className="font-mono text-[11px] text-muted-foreground">
                    {g.done_tasks}/{g.total_tasks} concluídas ({pct}%) {g.needs_estimate > 0 ? `· ${g.needs_estimate} sem estimativa` : ""}
                  </div>
                </div>
                <svg
                  className="mt-2 h-2 w-full overflow-hidden rounded-full"
                  viewBox="0 0 100 6"
                  preserveAspectRatio="none"
                  role="progressbar"
                  aria-valuenow={pct}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-label={`Progresso do marco ${g.name}: ${pct}%`}
                >
                  <rect width="100" height="6" rx="3" fill="var(--secondary)" />
                  <rect width={pct} height="6" rx="3" fill="var(--primary)" />
                </svg>
                <div className="mt-3 grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                  {g.tasks.map((t) => (
                    <div key={t.id} className="min-w-0 truncate rounded-md border px-2.5 py-1.5 text-xs">
                      <span className="font-mono text-muted-foreground">{t.external_key}</span> {t.title_sanitized}
                    </div>
                  ))}
                </div>
              </Card>
            );
          })}
        </div>
      )}
    </>
  );
}
