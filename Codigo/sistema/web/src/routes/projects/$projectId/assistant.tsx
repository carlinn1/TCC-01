import { useEffect, useState } from "react";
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
  notice?: string;
}

interface AIModelCatalog {
  default_label: string;
  mode?: "live" | "stub";
  providers: {
    id: string;
    label: string;
    configured: boolean;
    models: { id: string; label: string; unavailable?: boolean }[];
  }[];
}

function AssistantPage() {
  const { projectId } = Route.useParams();
  const { state, loadProjectDetails } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);
  const [loadingMode, setLoadingMode] = useState<string | null>(null);
  const [result, setResult] = useState<AIAnalyzeResponse | null>(null);

  const [catalog, setCatalog] = useState<AIModelCatalog | null>(null);
  const [catalogError, setCatalogError] = useState(false);
  const [providerId, setProviderId] = useState("");
  const [modelId, setModelId] = useState("");
  const provider = catalog?.providers.find((item) => item.id === providerId);
  const selectedModel = provider?.models.find((item) => item.id === modelId);
  const actionsDisabled = loadingMode !== null ||
    (providerId !== "" && (!provider?.configured || !selectedModel || !!selectedModel.unavailable));

  useEffect(() => {
    if (isMockMode) return;
    const controller = new AbortController();
    setCatalog(null);
    setCatalogError(false);
    setProviderId("");
    setModelId("");
    void apiRequest<AIModelCatalog>(`/api/v1/projects/${projectId}/ai/models`, {
      signal: controller.signal,
    }).then((next) => {
      if (!controller.signal.aborted) setCatalog(next);
    }).catch(() => {
      if (!controller.signal.aborted) setCatalogError(true);
    });
    return () => controller.abort();
  }, [projectId]);

  if (!project) return null;

  const triggerAI = async (mode: "summary" | "draft_risk" | "what_if") => {
    setLoadingMode(mode);
    try {
      if (!isMockMode) {
        const res = await apiRequest<AIAnalyzeResponse>(`/api/v1/projects/${projectId}/ai/analyze`, {
          method: "POST",
          body: JSON.stringify(providerId ? { mode, provider: providerId, model: modelId } : { mode }),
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
        description="Escolha o modelo para gerar resumos, sugerir riscos ou propor replanejamentos sujeitos à aprovação humana."
      />
      {!isMockMode && catalog?.mode === "stub" && providerId === "" && (
        <div className="mb-5 flex items-start gap-2.5 rounded-xl border border-warning/35 bg-warning-soft p-3.5 text-xs text-warning" role="status">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          <div>
            <strong>Modo simulado (stub):</strong> nenhuma chave de provedor real está configurada como padrão no servidor. Selecione um provedor configurado abaixo ou adicione uma chave de API no ambiente.
          </div>
        </div>
      )}
      <fieldset disabled={loadingMode !== null} className="mb-6 rounded-xl border bg-card px-4 pb-4">
        <legend className="px-1 text-sm font-semibold">Modelo de análise</legend>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="grid gap-1.5 text-sm font-medium">
            Provedor
            <select
              className="h-10 w-full min-w-0 rounded-md border bg-background px-3 text-base focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-60 sm:h-9 sm:text-sm"
              value={providerId}
              onChange={(event) => {
                const nextProvider = catalog?.providers.find((item) => item.id === event.target.value);
                setProviderId(event.target.value);
                setModelId(nextProvider?.models.find((model) => !model.unavailable)?.id ?? "");
              }}
              disabled={!catalog}
            >
              <option value="">{isMockMode ? "Demonstração" : "Padrão do servidor"}</option>
              {catalog?.providers.map((item) => (
                <option key={item.id} value={item.id} disabled={!item.configured}>
                  {item.label}{item.configured ? "" : " · sem chave"}
                </option>
              ))}
            </select>
          </label>
          <label className="grid gap-1.5 text-sm font-medium">
            Modelo
            <select
              className="h-10 w-full min-w-0 rounded-md border bg-background px-3 text-base focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-60 sm:h-9 sm:text-sm"
              value={modelId}
              onChange={(event) => setModelId(event.target.value)}
              disabled={!provider}
            >
              {!provider && <option value="">{catalog?.default_label ?? (isMockMode ? "IA simulada" : "Padrão")}</option>}
              {provider?.models.map((model) => (
                <option key={model.id} value={model.id} disabled={model.unavailable}>{model.label}</option>
              ))}
            </select>
          </label>
        </div>
        {catalogError && <p role="status" className="mt-2 text-xs text-muted-foreground">Catálogo indisponível. O modelo padrão continua acessível.</p>}
      </fieldset>

      <div className="grid gap-4 md:grid-cols-3">
        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-primary">CATEGORIA 1 · AUTÔNOMA</div>
            <h3 className="mt-1 text-sm font-semibold">Resumo Tático Verificado</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Resume o andamento com contagens verificadas das tarefas registradas no projeto.</p>
          </div>
          <Button className="mt-4 w-full" onClick={() => void triggerAI("summary")} disabled={actionsDisabled}>
            <Sparkles className="h-4 w-4" />{loadingMode === "summary" ? "Analisando…" : "Gerar Resumo Tático"}
          </Button>
        </div>

        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-warning">CATEGORIA 1 · QUARENTENA</div>
            <h3 className="mt-1 text-sm font-semibold">Detectar Riscos Ocultos</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Sugere rascunhos em draft_risks (peso zero no simulador, cota máxima de 3 por versão de estado).</p>
          </div>
          <Button variant="secondary" className="mt-4 w-full" onClick={() => void triggerAI("draft_risk")} disabled={actionsDisabled}>
            <AlertTriangle className="h-4 w-4" />{loadingMode === "draft_risk" ? "Buscando…" : "Sugerir Risco (Quarentena)"}
          </Button>
        </div>

        <div className="flex flex-col justify-between rounded-xl border bg-card p-5">
          <div>
            <div className="font-mono text-[10px] text-destructive">CATEGORIA 2 · REQUER APROVAÇÃO</div>
            <h3 className="mt-1 text-sm font-semibold">Propor Replanejamento What-If</h3>
            <p className="mt-2 text-xs leading-5 text-muted-foreground">Envia proposta para a Fila de Aprovação Humana com recálculo prévio CRN e trava simétrica de ±30%.</p>
          </div>
          <Button variant="outline" className="mt-4 w-full" onClick={() => void triggerAI("what_if")} disabled={actionsDisabled}>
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
          {result.notice && <p role="status" className="mt-2 text-xs text-muted-foreground">{result.notice}</p>}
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
