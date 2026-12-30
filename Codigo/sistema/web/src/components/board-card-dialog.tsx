import { useEffect, useState, type FormEvent } from "react";
import { Archive, ArrowRightCircle, Calculator, ExternalLink, Eye, FileText, GitPullRequest, Save, Tag, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import type { BoardStatusOption } from "@/components/boards-dialogs";
import type { BoardItemDTO } from "@/routes/projects/$projectId/boards";
import { ApiError, apiRequest } from "@/lib/api-client";
import { safeExternalUrl } from "@/lib/security-headers";

interface BoardCardDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  boardId: string;
  item: BoardItemDTO | null;
  columns: BoardStatusOption[];
  statusFieldId?: string | undefined;
  canWrite: boolean;
  totalFloat?: number | undefined;
  criticalityIndex?: number | undefined;
  onMoveColumn: (item: BoardItemDTO, optionId: string) => void;
  onItemPatched: (updated: BoardItemDTO) => void;
  onItemRemoved: (itemId: string) => void;
  onOpenActivityDetail: (item: BoardItemDTO) => void;
  onScopeError: (code: string, message: string) => void;
}

function handleActionError(err: unknown, onScopeError: (code: string, msg: string) => void) {
  if (err instanceof ApiError && err.code) {
    if (err.code === "INSUFFICIENT_SCOPES" || err.code === "GITHUB_ORG_POLICY_BLOCKED" || err.code === "GITHUB_PERMISSION_DENIED") {
      onScopeError(err.code, err.message);
    }
  }
  toast.error(err instanceof Error ? err.message : "Não foi possível concluir a ação.");
}

function CardKindHeader({ item }: { item: BoardItemDTO }) {
  if (item.content_type === "PullRequest") {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-primary/10 px-2 py-0.5 font-mono text-[10px] font-medium text-primary">
        <GitPullRequest className="h-3 w-3" /> PR #{item.content_number ?? "—"}
      </span>
    );
  }
  if (item.content_type === "DraftIssue") {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-secondary px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
        <FileText className="h-3 w-3" /> Rascunho
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 rounded bg-secondary px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
      <Tag className="h-3 w-3" /> Issue #{item.content_number ?? "—"}
    </span>
  );
}

/**
 * Detail modal for inspecting, editing, converting, archiving, deleting a Kanban card,
 * and calibrating PERT estimates inline when linked to a Tática task.
 */
export function BoardCardDialog({
  open,
  onOpenChange,
  projectId,
  boardId,
  item,
  columns,
  statusFieldId,
  canWrite,
  totalFloat,
  criticalityIndex,
  onMoveColumn,
  onItemPatched,
  onItemRemoved,
  onOpenActivityDetail,
  onScopeError,
}: BoardCardDialogProps) {
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [savingText, setSavingText] = useState(false);
  const [tO, setTO] = useState("1");
  const [tM, setTM] = useState("2");
  const [tP, setTP] = useState("4");
  const [savingPert, setSavingPert] = useState(false);
  const [converting, setConverting] = useState(false);
  const [archiving, setArchiving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const itemId = item?.id;
  useEffect(() => {
    if (!item || !open) return;
    setTitle(item.title ?? "");
    setBody(item.body ?? "");
    setTO(String(item.t_o ?? 1));
    setTM(String(item.t_m ?? 2));
    setTP(String(item.t_p ?? 4));
    setConfirmDelete(false);
    // Reset form only when opening the modal or switching to a different card (prevents background refresh wipe).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [itemId, open]);

  if (!item) return null;

  const isDraft = item.content_type === "DraftIssue";
  const isIssue = item.content_type === "Issue";
  const isPR = item.content_type === "PullRequest";
  const canEditText = canWrite && (isDraft || isIssue);
  const safeUrl = safeExternalUrl(item.html_url);
  const hasLinkedTask = Boolean(item.task_id);
  const isDoneColumn = /done|conclu|feito/i.test(item.status_name ?? "");
  const encodedBoard = encodeURIComponent(boardId);
  const encodedItem = encodeURIComponent(item.id);

  const handleSaveText = async (e: FormEvent) => {
    e.preventDefault();
    if (!canEditText || !title.trim()) return;
    setSavingText(true);
    try {
      const payload: { title: string; body?: string } = { title: title.trim() };
      if (body !== (item.body ?? "")) {
        payload.body = body;
      }
      const res = await apiRequest<{ title: string; body?: string }>(
        `/api/v1/projects/${projectId}/github/boards/${encodedBoard}/items/${encodedItem}`,
        { method: "PATCH", body: JSON.stringify(payload) },
      );
      onItemPatched({ ...item, title: res.title, ...(res.body !== undefined ? { body: res.body } : {}) });
      toast.success("Cartão atualizado no GitHub.");
    } catch (err) {
      handleActionError(err, onScopeError);
    } finally {
      setSavingText(false);
    }
  };

  const handleSavePert = async (e: FormEvent) => {
    e.preventDefault();
    if (!item.task_id || !canWrite) return;
    const o = Number(tO);
    const m = Number(tM);
    const p = Number(tP);
    if (!(o > 0 && o <= m && m <= p)) {
      toast.error("As estimativas PERT devem satisfazer 0 < t_o ≤ t_m ≤ t_p.");
      return;
    }
    setSavingPert(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/tasks/${encodeURIComponent(item.task_id)}/estimate`, {
        method: "PATCH",
        body: JSON.stringify({ t_o: o, t_m: m, t_p: p }),
      });
      onItemPatched({ ...item, t_o: o, t_m: m, t_p: p, needs_estimate: false, has_task: true });
      toast.success("Estimativas PERT atualizadas.");
    } catch (err) {
      handleActionError(err, onScopeError);
    } finally {
      setSavingPert(false);
    }
  };

  const handleConvert = async () => {
    if (!isDraft || !canWrite) return;
    setConverting(true);
    try {
      const res = await apiRequest<{ item: BoardItemDTO; issue_number: number }>(
        `/api/v1/projects/${projectId}/github/boards/${encodedBoard}/items/${encodedItem}/convert`,
        { method: "POST" },
      );
      onItemPatched(res.item);
      toast.success(`Rascunho convertido na Issue #${res.issue_number}.`);
    } catch (err) {
      handleActionError(err, onScopeError);
    } finally {
      setConverting(false);
    }
  };

  const handleArchive = async () => {
    if (!canWrite) return;
    setArchiving(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/github/boards/${encodedBoard}/items/${encodedItem}/archive`, { method: "POST" });
      onItemRemoved(item.id);
      onOpenChange(false);
      toast.success("Cartão arquivado no GitHub Projects.");
    } catch (err) {
      handleActionError(err, onScopeError);
    } finally {
      setArchiving(false);
    }
  };

  const handleDelete = async () => {
    if (!canWrite) return;
    setDeleting(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/github/boards/${encodedBoard}/items/${encodedItem}`, { method: "DELETE" });
      onItemRemoved(item.id);
      onOpenChange(false);
      toast.success(isDraft ? "Rascunho excluído definitivamente." : "Cartão removido do quadro.");
    } catch (err) {
      handleActionError(err, onScopeError);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-2rem)] max-w-xl max-h-[90vh] flex flex-col overflow-hidden p-5 sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12">
          <div className="flex flex-wrap items-center gap-2">
            <CardKindHeader item={item} />
            {!canWrite && <span className="rounded-full bg-secondary px-2 py-0.5 text-[10px] text-muted-foreground">Somente leitura</span>}
          </div>
          <DialogTitle className="mt-1 break-words text-base leading-snug">{item.title || "Detalhes do cartão"}</DialogTitle>
          <DialogDescription className="sr-only">Gerenciamento detalhado do cartão Kanban.</DialogDescription>
        </DialogHeader>
        <div className="min-h-0 min-w-0 flex-1 space-y-4 overflow-y-auto overflow-x-hidden pr-0.5">

        <div className="flex flex-wrap items-center gap-2 border-b pb-3">
          {canWrite && statusFieldId && columns.length > 0 && (
            <Select value={item.status_option_id || undefined} onValueChange={(val) => onMoveColumn(item, val)}>
              <SelectTrigger size="sm" aria-label="Alterar coluna do cartão" className="h-10 w-full bg-background text-base sm:h-8 sm:w-44 sm:text-xs">
                <SelectValue placeholder="Sem coluna" />
              </SelectTrigger>
              <SelectContent>
                {columns.map((c) => (
                  <SelectItem key={c.id} value={c.id}>{c.name}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          {(isIssue || isPR) && item.content_number && (
            <Button type="button" size="sm" variant="outline" className="h-8 gap-1.5 text-xs" onClick={() => onOpenActivityDetail(item)}>
              <Eye className="h-3.5 w-3.5" /> Leitura completa
            </Button>
          )}
          {safeUrl && (
            <a href={safeUrl} target="_blank" rel="noopener noreferrer" className="inline-flex h-8 items-center gap-1 rounded-md border px-2.5 text-xs text-primary hover:bg-primary/5">
              GitHub <ExternalLink className="h-3 w-3" />
            </a>
          )}
        </div>

        {canEditText ? (
          <form onSubmit={handleSaveText} className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="card-edit-title" className="text-xs">Título</Label>
              <Input id="card-edit-title" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={120} required className="text-base sm:text-xs" />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="card-edit-body" className="text-xs">Descrição</Label>
              <Textarea id="card-edit-body" value={body} onChange={(e) => setBody(e.target.value)} maxLength={4000} rows={4} className="text-base sm:text-xs" placeholder="Exibida em texto puro sem execução de HTML." />
            </div>
            <div className="flex justify-end">
              <Button type="submit" size="sm" disabled={savingText || !title.trim()} className="gap-1.5">
                <Save className="h-3.5 w-3.5" /> {savingText ? "Salvando…" : "Salvar alterações"}
              </Button>
            </div>
          </form>
        ) : (
          <div className="rounded-lg border bg-secondary/30 p-3 text-xs leading-relaxed text-muted-foreground whitespace-pre-wrap break-words [overflow-wrap:anywhere]">
            {item.body?.trim() || "Sem descrição registrada."}
          </div>
        )}

        {isDraft && canWrite && (
          <div className="rounded-lg border border-primary/30 bg-primary/5 p-3">
            <p className="text-[11px] leading-relaxed text-muted-foreground">
              Rascunhos ainda não entram no cálculo de prazo — converta em Issue para calibrar PERT e simular no Monte Carlo.
            </p>
            <Button type="button" size="sm" variant="outline" onClick={() => void handleConvert()} disabled={converting} className="mt-2.5 gap-1.5 border-primary/40 text-primary hover:bg-primary/10">
              <ArrowRightCircle className="h-3.5 w-3.5" />
              {converting ? "Convertendo…" : "Converter em Issue do repositório"}
            </Button>
          </div>
        )}

        {hasLinkedTask && (
          <div className="rounded-lg border bg-card/80 p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 text-xs font-semibold">
                <Calculator className="h-3.5 w-3.5 text-primary" /> Métricas &amp; Calibração PERT (Tática)
              </div>
              <div className="flex flex-wrap gap-1.5 font-mono text-[10px]">
                <span className="rounded bg-secondary px-1.5 py-0.5 tabular-nums">c_i {Math.round((item.progress ?? 0) * 100)}%</span>
                {totalFloat !== undefined && <span className="rounded bg-secondary px-1.5 py-0.5 tabular-nums">TF {totalFloat.toFixed(1)}</span>}
                {criticalityIndex !== undefined && criticalityIndex > 0 && (
                  <span className="rounded bg-primary/15 px-1.5 py-0.5 text-primary tabular-nums">IC {Math.round(criticalityIndex * 100)}%</span>
                )}
                {item.needs_estimate && <span className="rounded bg-warning-soft px-1.5 py-0.5 text-warning">Estimativa pendente</span>}
              </div>
            </div>
            {canWrite && (
              <form onSubmit={handleSavePert} className="mt-3 grid grid-cols-3 gap-2 sm:grid-cols-[1fr_1fr_1fr_auto] sm:items-end">
                <div className="space-y-1">
                  <Label htmlFor="pert-to" className="text-[10px] text-muted-foreground">Otimista (t_o)</Label>
                  <Input id="pert-to" type="number" step="any" min="0.01" value={tO} onChange={(e) => setTO(e.target.value)} className="h-10 font-mono text-base sm:h-8 sm:text-xs" />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="pert-tm" className="text-[10px] text-muted-foreground">Provável (t_m)</Label>
                  <Input id="pert-tm" type="number" step="any" min="0.01" value={tM} onChange={(e) => setTM(e.target.value)} className="h-10 font-mono text-base sm:h-8 sm:text-xs" />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="pert-tp" className="text-[10px] text-muted-foreground">Pessimista (t_p)</Label>
                  <Input id="pert-tp" type="number" step="any" min="0.01" value={tP} onChange={(e) => setTP(e.target.value)} className="h-10 font-mono text-base sm:h-8 sm:text-xs" />
                </div>
                <Button type="submit" size="sm" disabled={savingPert} className="col-span-3 h-10 sm:col-span-1 sm:h-8">
                  {savingPert ? "Salvando…" : "Salvar PERT"}
                </Button>
              </form>
            )}
          </div>
        )}

        {canWrite && (
          <div className="space-y-2 border-t pt-3">
            {confirmDelete ? (
              <div className="rounded-lg border border-destructive/40 bg-danger-soft p-3 text-xs">
                <p className="font-medium text-destructive">
                  {isDraft
                    ? "Atenção: excluir este rascunho remove o item definitivamente do GitHub Projects."
                    : "Isso removerá o cartão apenas deste quadro, sem apagar a issue ou PR no repositório."}
                </p>
                <div className="mt-2.5 flex justify-end gap-2">
                  <Button type="button" size="sm" variant="outline" onClick={() => setConfirmDelete(false)}>Cancelar</Button>
                  <Button type="button" size="sm" variant="destructive" onClick={() => void handleDelete()} disabled={deleting}>
                    {deleting ? "Removendo…" : isDraft ? "Excluir rascunho" : "Remover do quadro"}
                  </Button>
                </div>
              </div>
            ) : (
              <div className="flex flex-wrap items-center justify-between gap-2">
                <Button type="button" size="sm" variant="outline" onClick={() => void handleArchive()} disabled={archiving} className="gap-1.5 text-xs">
                  <Archive className="h-3.5 w-3.5" />
                  {archiving ? "Arquivando…" : isDoneColumn ? "Arquivar concluído" : "Arquivar"}
                </Button>
                <Button type="button" size="sm" variant="ghost" onClick={() => setConfirmDelete(true)} className="gap-1.5 text-xs text-destructive hover:bg-danger-soft hover:text-destructive">
                  <Trash2 className="h-3.5 w-3.5" /> Remover do quadro
                </Button>
              </div>
            )}
          </div>
        )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
