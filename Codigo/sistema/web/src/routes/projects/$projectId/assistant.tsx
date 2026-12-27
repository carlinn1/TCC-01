import { useState } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { AlertTriangle, CheckCircle2, ShieldCheck, Sparkles } from "lucide-react";
import { toast } from "sonner";
import { PageHeader, showError } from "@/components/common";
import { Button } from "@/components/ui/button";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";

export const Route = createFileRoute("/projects/$projectId/assistant")({
  head: () => ({
    meta: [
      { title: "Assistente IA Governada · Tática" },
      { name: "description", content: "Acione sínteses e propostas what-if da IA sob contenção fail-closed." },
    ],
  }),
  component: AssistantPage,
});

interface AIAnalyzeResponse {
  status: string;
  category: number;
  audit_event: string;
  mutates_baseline_directly: boolean;
  numeric_verified: boolean;
  summary_text: string;
  action_type: string;
  reason?: string;
}

function AssistantPage() {
  const { projectId } = Route.useParams();
  const { state, loadProjectDetails } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);
  const [loadingMode, setLoadingMode] = useState<string | null>(null);
  const [result, setResult] = useState<AIAnalyzeResponse | null>(null);

  if (!project) return null;

  const triggerAI = async (mode: "summary" | "draft_risk" | "what_if") => {
    setLoadingMode(mode);
    try {
      if (!isMockMode) {
        const res = await apiRequest<AIAnalyzeResponse>(`/api/v1/projects/${projectId}/ai/analyze`, {
          method: "POST",
          body: JSON.stringify({ mode }),
        });
        setResult(res);
        await loadProjectDetails(projectId);
      } else {
        setResult({
          status: mode === "what_if" ? "PENDING_APPROVAL" : "ALLOWED_CAT1",
          category: mode === "what_if" ? 2 : 1,
          audit_event: mode === "summary" ? "GENERATE_STATUS_SUMMARY" : mode === "draft_risk" ? "CREATE_DRAFT_RISK" : "PROPOSAL_QUEUED_UPDATE_TASK_ESTIMATES",
          mutates_baseline_directly: false,
          numeric_verified: true,
          action_type: mode === "summary" ? "GENERATE_STATUS_SUMMARY" : mode === "draft_risk" ? "CREATE_DRAFT_RISK" : "UPDATE_TASK_ESTIMATES",
          summary_text: `Análise tática (texto puro verificado) para ${project.name}: P85 atual em ${project.scenario?.p85 ?? "—"} d.u. frente à meta de ${project.targetDays} d.u. Nenhuma alteração aplicada automaticamente à linha de base.`,
        });
      }
      toast.success("Análise governada concluída.");
    } catch (error) {
      showError(error);
    } finally {
      setLoadingMode(null);
    }
  };

  return (
    <>
      <PageHeader
        eyebrow="RF07 / RF08 · Camada Agêntica Isolada"
        title="Assistente IA Governada"
        description="Acione Gemini 2.5 Flash ou Llama-3 (temperature = 0.0) sobre a allowlist sanitizada em 5 estágios. Toda saída passa pelo classificador fail-closed e verificador numérico."
      />
      <div className="mb-6 grid gap-3 rounded-xl border border-primary/20 bg-accent/40 p-4 sm:grid-cols-3">
        <div>
          <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Motor & Temperatura</div>
          <div className="mt-1 font-mono text-xs font-semibold">Gemini 2.5 Flash / Llama-3 · t=0.0</div>
        </div>
        <div>
          <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Isolamento & Cota</div>
          <div className="mt-1 font-mono text-xs font-semibold">ai-isolated-net · 6 req/min</div>
        </div>
        <div>
          <div className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">Política de Mutação</div>
          <div className="mt-1 flex items-center gap-1.5 text-xs font-semibold text-primary"><ShieldCheck className="h-4 w-4" />Zero escrita direta no banco</div>
        </div>
      </div>

      <div className="grid gap-4 md:grid-cols-3">
        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-primary">CATEGORIA 1 · AUTÔNOMA</div>
            <h3 className="mt-1 text-sm font-semibold">Resumo Tático Verificado</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Sintetiza desvios de prazo e criticidade com conferência determinística dos números citados (±0,05 / ±0,01).</p>
          </div>
          <Button className="mt-4 w-full" onClick={() => void triggerAI("summary")} disabled={loadingMode !== null}>
            <Sparkles className="h-4 w-4" />{loadingMode === "summary" ? "Analisando…" : "Gerar Resumo Tático"}
          </Button>
        </div>

        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-warning">CATEGORIA 1 · QUARENTENA</div>
            <h3 className="mt-1 text-sm font-semibold">Detectar Riscos Ocultos</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Sugere rascunhos em draft_risks (peso zero no simulador, cota máxima de 3 por versão de estado).</p>
          </div>
          <Button variant="secondary" className="mt-4 w-full" onClick={() => void triggerAI("draft_risk")} disabled={loadingMode !== null}>
            <AlertTriangle className="h-4 w-4" />{loadingMode === "draft_risk" ? "Buscando…" : "Sugerir Risco (Quarentena)"}
          </Button>
        </div>

        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-destructive">CATEGORIA 2 · REQUER APROVAÇÃO</div>
            <h3 className="mt-1 text-sm font-semibold">Propor Replanejamento What-If</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Envia proposta para a Fila de Aprovação Humana com recálculo prévio CRN e trava simétrica de ±30%.</p>
          </div>
          <Button variant="outline" className="mt-4 w-full" onClick={() => void triggerAI("what_if")} disabled={loadingMode !== null}>
            <CheckCircle2 className="h-4 w-4" />{loadingMode === "what_if" ? "Simulando…" : "Gerar Proposta What-If"}
          </Button>
        </div>
      </div>

      {result && (
        <div className="mt-6 rounded-xl border bg-card p-5">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
            <div className="flex items-center gap-2 text-xs font-semibold">
              <ShieldCheck className="h-4 w-4 text-primary" />
              Veredito do Servidor: <span className="font-mono">{result.status}</span> (Cat. {result.category})
            </div>
            <span className="rounded bg-secondary px-2 py-0.5 font-mono text-[10px] text-muted-foreground">{result.audit_event}</span>
          </div>
          {/* RNF04: renderização estritamente em texto puro, zero HTML/Markdown ativo */}
          <p className="mt-4 whitespace-pre-wrap font-mono text-xs leading-6 text-foreground">{result.summary_text || result.reason}</p>
          {result.category === 2 && (
            <div className="mt-4">
              <Button size="sm" asChild>
                <Link to="/projects/$projectId/approvals" params={{ projectId }}>Abrir Fila de Aprovação Humana</Link>
              </Button>
            </div>
          )}
        </div>
      )}
    </>
  );
}
