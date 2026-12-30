import { useCallback, useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { Calculator, GitPullRequest, Sparkles } from "lucide-react";
import { toast } from "sonner";
import { EmptyState, PageHeader } from "@/components/common";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";

export const Route = createFileRoute("/projects/$projectId/estimates")({
  component: EstimatesPage,
});

type TaskDTO = {
  id: string;
  external_key: string;
  title_sanitized: string;
  t_o: number;
  t_m: number;
  t_p: number;
  status: string;
  needs_estimate?: boolean;
};

function EstimatesPage() {
  const { projectId } = Route.useParams();
  const { state } = useDemo();
  const project = state.projects.find((p) => p.id === projectId);
  const canManage = project?.userRole === "MANAGER";

  const [tasks, setTasks] = useState<TaskDTO[]>([]);
  const [drafts, setDrafts] = useState<Record<string, { to: string; tm: string; tp: string }>>({});
  const [loading, setLoading] = useState(!isMockMode);

  const load = useCallback(async () => {
    if (isMockMode) return;
    setLoading(true);
    try {
      const list = await apiRequest<TaskDTO[]>(`/api/v1/projects/${projectId}/tasks?limit=100`);
      const arr = Array.isArray(list) ? list : [];
      setTasks(arr);
      const next: Record<string, { to: string; tm: string; tp: string }> = {};
      for (const t of arr) {
        next[t.id] = { to: String(t.t_o), tm: String(t.t_m), tp: String(t.t_p) };
      }
      setDrafts(next);
    } catch {
      setTasks([]);
    } finally {
      setLoading(false);
    }
  }, [projectId]);

  useEffect(() => { void load(); }, [load]);

  const pending = tasks.filter((t) => t.needs_estimate);

  async function saveEstimate(taskId: string) {
    const d = drafts[taskId];
    if (!d) return;
    const to = Number(d.to);
    const tm = Number(d.tm);
    const tp = Number(d.tp);
    if (!(to > 0 && to <= tm && tm <= tp)) {
      toast.error("Use valores válidos: 0 < otimista ≤ provável ≤ pessimista.");
      return;
    }
    try {
      await apiRequest(`/api/v1/projects/${projectId}/tasks/${taskId}/estimate`, {
        method: "PATCH",
        body: JSON.stringify({ t_o: to, t_m: tm, t_p: tp }),
      });
      toast.success("Estimativa PERT salva.");
      await load();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Erro ao salvar estimativa.");
    }
  }

  async function bootstrapFromPRs() {
    try {
      const res = await apiRequest<{ created?: number }>(`/api/v1/projects/${projectId}/tasks/bootstrap-from-github`, {
        method: "POST",
        body: JSON.stringify({ confirm: true }),
      });
      toast.success(`${res.created ?? 0} tarefas sugeridas a partir dos PRs criadas.`);
      await load();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Falha ao sugerir tarefas.");
    }
  }

  return (
    <>
      <PageHeader
        eyebrow="Calibração PERT"
        title="Estimativas pendentes"
        description="Preencha otimista (t_o), provável (t_m) e pessimista (t_p) das tarefas importadas do GitHub para destravar o cálculo oficial de P50 e P85."
        actions={
          canManage && tasks.length === 0 ? (
            <Button onClick={() => void bootstrapFromPRs()}>
              <Sparkles className="h-4 w-4" /> Criar tarefas a partir dos PRs
            </Button>
          ) : undefined
        }
      />

      <Card>
        {loading ? (
          <div className="p-8 text-center text-xs text-muted-foreground">Carregando fila de estimativas…</div>
        ) : pending.length === 0 ? (
          <EmptyState
            icon={tasks.length === 0 ? <GitPullRequest className="h-5 w-5" /> : <Calculator className="h-5 w-5" />}
            title={tasks.length === 0 ? "Nenhuma tarefa importada" : "Todas as tarefas estimadas"}
            description={
              tasks.length === 0
                ? "Se este repositório não usa issues, use o botão acima para criar tarefas a partir dos PRs."
                : "Todas as tarefas ativas já possuem estimativas PERT validadas pelo gestor."
            }
          />
        ) : (
          <div className="divide-y">
            {pending.map((t) => {
              const d = drafts[t.id] ?? { to: "1", tm: "2", tp: "4" };
              return (
                <div key={t.id} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center">
                  <div className="min-w-0 flex-1">
                    <div className="break-words text-sm font-medium sm:truncate">{t.external_key} {t.title_sanitized}</div>
                    <div className="font-mono text-[10px] text-warning">Aguardando estimativa PERT</div>
                  </div>
                  <div className="grid w-full grid-cols-3 gap-2 sm:flex sm:w-auto sm:items-center">
                    <Input className="h-10 w-full min-w-0 font-mono text-base sm:h-8 sm:w-16 sm:text-xs" type="number" step="any" min="0.01" value={d.to} onChange={(e) => setDrafts((p) => ({ ...p, [t.id]: { ...d, to: e.target.value } }))} aria-label="Otimista" placeholder="t_o" />
                    <Input className="h-10 w-full min-w-0 font-mono text-base sm:h-8 sm:w-16 sm:text-xs" type="number" step="any" min="0.01" value={d.tm} onChange={(e) => setDrafts((p) => ({ ...p, [t.id]: { ...d, tm: e.target.value } }))} aria-label="Provável" placeholder="t_m" />
                    <Input className="h-10 w-full min-w-0 font-mono text-base sm:h-8 sm:w-16 sm:text-xs" type="number" step="any" min="0.01" value={d.tp} onChange={(e) => setDrafts((p) => ({ ...p, [t.id]: { ...d, tp: e.target.value } }))} aria-label="Pessimista" placeholder="t_p" />
                    <Button size="sm" className="col-span-3 h-10 w-full sm:h-8 sm:w-auto" disabled={!canManage} onClick={() => void saveEstimate(t.id)}>Salvar</Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Card>
    </>
  );
}
