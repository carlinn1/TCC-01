import { useEffect, useMemo, useState, type FormEvent } from "react";
import { AlertTriangle, Check, ExternalLink, GitPullRequest, Kanban, Link2, Plus, RefreshCw, Search, Tag } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { ApiError, apiRequest } from "@/lib/api-client";
import { safeExternalUrl } from "@/lib/security-headers";
import { cn } from "@/lib/utils";

const NO_COLUMN_VALUE = "__none__";

/**
 * Extracts a validated projectId strictly from `/projects/{projectId}/boards` OAuth return_to values.
 */
export function extractBoardsReturnToPath(raw: string | null): string | null {
  if (!raw) return null;
  const match = raw.match(/^\/projects\/([A-Za-z0-9_-]+)\/boards$/);
  return match?.[1] ?? null;
}

export interface BoardStatusOption {
  id: string;
  name: string;
  color?: string;
  description?: string;
}

export interface AvailableBoardItem {
  id: string;
  number: number;
  title: string;
  url: string;
  closed: boolean;
}

export interface CreatedBoardPayload {
  id: string;
  number: number;
  title: string;
  url: string;
  closed?: boolean;
  columns?: BoardStatusOption[];
}

export interface CreatedItemPayload {
  id: string;
  type: string;
  content_type: string;
  content_number?: number | undefined;
  title: string;
  body?: string | undefined;
  status_option_id?: string | undefined;
  status_name?: string | undefined;
  has_task?: boolean | undefined;
  task_id?: string | undefined;
  progress?: number | undefined;
  t_o?: number | undefined;
  t_m?: number | undefined;
  t_p?: number | undefined;
  needs_estimate?: boolean | undefined;
}

interface SyncedActivityCandidate {
  id: string;
  type: "ISSUE" | "PR" | "COMMIT" | "CI";
  title: string;
  state?: string;
  number: number;
}

interface PartialBoardState {
  boardId: string;
  boardNumber: number;
  boardUrl?: string | undefined;
}

function readErrorPayload(err: unknown): {
  code?: string | undefined;
  message: string;
  boardId?: string | undefined;
  boardNumber?: number | undefined;
  boardUrl?: string | undefined;
} {
  if (err instanceof ApiError) {
    const body = err.payload;
    return {
      code: err.code,
      message: err.message,
      boardId: typeof body?.["board_id"] === "string" ? body["board_id"] : undefined,
      boardNumber: typeof body?.["board_number"] === "number" ? body["board_number"] : undefined,
      boardUrl: typeof body?.["board_url"] === "string" ? body["board_url"] : undefined,
    };
  }
  return { message: err instanceof Error ? err.message : "Erro ao comunicar com o servidor." };
}

function isScopeCode(code?: string): boolean {
  return code === "INSUFFICIENT_SCOPES" || code === "GITHUB_ORG_POLICY_BLOCKED" || code === "GITHUB_PERMISSION_DENIED";
}

function parseCandidateNumber(item: { id: string; type: string; title: string }): number {
  if (item.type === "PR") {
    const n = Number(item.id.replace(/^pr-/, ""));
    return Number.isFinite(n) && n > 0 ? n : 0;
  }
  const m = item.title.match(/^#(\d+)/);
  return m?.[1] ? Number(m[1]) : 0;
}

/**
 * Dialog for creating a new GitHub Project v2 and linking it to the current repository,
 * with partial-failure recovery to retry linking without creating duplicate boards.
 */
export function CreateBoardDialog({
  open,
  onOpenChange,
  projectId,
  onSuccess,
  onScopeError,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  onSuccess: (created?: CreatedBoardPayload) => void;
  onScopeError: (code: string, message: string) => void;
}) {
  const [title, setTitle] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [partial, setPartial] = useState<PartialBoardState | null>(null);

  useEffect(() => {
    if (!open) {
      setTitle("");
      setPartial(null);
    }
  }, [open]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) return;
    setSubmitting(true);
    try {
      const created = await apiRequest<CreatedBoardPayload>(`/api/v1/projects/${projectId}/github/boards`, {
        method: "POST",
        body: JSON.stringify({ title: trimmed }),
      });
      toast.success("Quadro criado e vinculado ao repositório.");
      onOpenChange(false);
      onSuccess(created);
    } catch (err) {
      const errDetail = readErrorPayload(err);
      if (errDetail.code === "PARTIAL_BOARD_CREATED" && errDetail.boardId) {
        setPartial({ boardId: errDetail.boardId, boardNumber: errDetail.boardNumber ?? 0, boardUrl: errDetail.boardUrl });
        toast.warning("Quadro criado no GitHub, mas falhou ao vincular ao repositório.");
        return;
      }
      if (isScopeCode(errDetail.code) && errDetail.code) {
        onScopeError(errDetail.code, errDetail.message);
      }
      toast.error(errDetail.message);
    } finally {
      setSubmitting(false);
    }
  };

  const handleRetryLink = async () => {
    if (!partial) return;
    setSubmitting(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/github/boards/link`, {
        method: "POST",
        body: JSON.stringify({ project_node_id: partial.boardId }),
      });
      toast.success("Quadro vinculado ao repositório com sucesso.");
      const linked: CreatedBoardPayload = {
        id: partial.boardId,
        number: partial.boardNumber,
        title: title.trim() || `Quadro #${partial.boardNumber}`,
        url: partial.boardUrl ?? "",
      };
      setPartial(null);
      onOpenChange(false);
      onSuccess(linked);
    } catch (err) {
      toast.error(readErrorPayload(err).message);
    } finally {
      setSubmitting(false);
    }
  };

  const safePartialUrl = partial ? safeExternalUrl(partial.boardUrl) : null;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-2rem)] max-w-md max-h-[90vh] flex flex-col overflow-hidden p-5 sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12">
          <DialogTitle className="flex items-center gap-2">
            <Kanban className="h-4 w-4 shrink-0 text-primary" />
            Criar quadro no GitHub Projects
          </DialogTitle>
          <DialogDescription>
            Cria um novo quadro Kanban no GitHub e vincula automaticamente à aba Projects deste repositório.
          </DialogDescription>
        </DialogHeader>

        {partial ? (
          <div className="min-h-0 min-w-0 flex-1 space-y-4 overflow-y-auto overflow-x-hidden pr-0.5">
            <div className="rounded-lg border border-warning/40 bg-warning-soft p-3 text-xs leading-5 text-warning">
              <div className="flex items-center gap-2 font-semibold">
                <AlertTriangle className="h-4 w-4 shrink-0" />
                Quadro #{partial.boardNumber || "—"} criado, mas ainda não vinculado
              </div>
              <p className="mt-1 text-foreground/80">
                Para evitar duplicar o quadro no GitHub, tente apenas concluir a vinculação ao repositório.
              </p>
              {safePartialUrl && (
                <a href={safePartialUrl} target="_blank" rel="noopener noreferrer" className="mt-2 inline-flex items-center gap-1 font-medium text-primary underline">
                  Abrir quadro no GitHub <ExternalLink className="h-3 w-3" />
                </a>
              )}
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Fechar</Button>
              <Button type="button" onClick={handleRetryLink} disabled={submitting} className="gap-1.5">
                <RefreshCw className="h-3.5 w-3.5" />
                {submitting ? "Vinculando…" : "Tentar vincular novamente"}
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <form onSubmit={handleSubmit} className="min-h-0 min-w-0 flex-1 space-y-4 overflow-y-auto overflow-x-hidden pr-0.5">
            <div className="space-y-2">
              <Label htmlFor="board-title">Título do quadro</Label>
              <Input
                id="board-title"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder="Ex.: Sprint 01 · Entrega MVP"
                maxLength={120}
                required
                className="text-base sm:text-sm"
              />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancelar</Button>
              <Button type="submit" disabled={submitting || !title.trim()}>
                {submitting ? "Criando…" : "Criar e vincular"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

/**
 * Dialog for listing unlinked owner/organization GitHub Projects v2 boards and linking one.
 */
export function LinkBoardDialog({
  open,
  onOpenChange,
  projectId,
  onSuccess,
  onScopeError,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  onSuccess: (linked?: CreatedBoardPayload) => void;
  onScopeError: (code: string, message: string) => void;
}) {
  const [boards, setBoards] = useState<AvailableBoardItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [linkingId, setLinkingId] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoading(true);
    void apiRequest<AvailableBoardItem[]>(`/api/v1/projects/${projectId}/github/boards/available`)
      .then((res) => {
        if (!cancelled) setBoards(Array.isArray(res) ? res : []);
      })
      .catch((err) => {
        if (cancelled) return;
        const errDetail = readErrorPayload(err);
        if (isScopeCode(errDetail.code) && errDetail.code) {
          onScopeError(errDetail.code, errDetail.message);
        }
        toast.error(errDetail.message);
        setBoards([]);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, projectId, onScopeError]);

  const handleLink = async (board: AvailableBoardItem) => {
    setLinkingId(board.id);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/github/boards/link`, {
        method: "POST",
        body: JSON.stringify({ project_node_id: board.id }),
      });
      toast.success("Quadro vinculado ao repositório.");
      onOpenChange(false);
      onSuccess({ id: board.id, number: board.number, title: board.title, url: board.url, closed: board.closed });
    } catch (err) {
      toast.error(readErrorPayload(err).message);
    } finally {
      setLinkingId(null);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-2rem)] max-w-lg max-h-[90vh] flex flex-col overflow-hidden p-5 sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12">
          <DialogTitle className="flex items-center gap-2">
            <Link2 className="h-4 w-4 shrink-0 text-primary" />
            Vincular quadro existente
          </DialogTitle>
          <DialogDescription>
            Selecione um quadro já existente na sua conta ou organização do GitHub para vincular a este repositório.
          </DialogDescription>
        </DialogHeader>
        <div className="min-h-0 min-w-0 flex-1 space-y-2 overflow-y-auto overflow-x-hidden py-2">
          {loading ? (
            <p className="py-6 text-center text-xs text-muted-foreground">Consultando quadros disponíveis no GitHub…</p>
          ) : boards.length === 0 ? (
            <p className="py-6 text-center text-xs text-muted-foreground">Nenhum quadro disponível encontrado para vincular.</p>
          ) : (
            boards.map((b) => {
              const safeUrl = safeExternalUrl(b.url);
              return (
                <div key={b.id} className="flex w-full min-w-0 items-center justify-between gap-3 rounded-lg border bg-background/60 p-3">
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-sm font-medium" title={b.title}>{b.title}</div>
                    <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
                      <span className="font-mono">#{b.number}</span>
                      {safeUrl && (
                        <a href={safeUrl} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 hover:text-primary">
                          GitHub <ExternalLink className="h-3 w-3" />
                        </a>
                      )}
                    </div>
                  </div>
                  <Button type="button" size="sm" className="shrink-0" onClick={() => void handleLink(b)} disabled={linkingId !== null}>
                    {linkingId === b.id ? "Vinculando…" : "Vincular"}
                  </Button>
                </div>
              );
            })
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function buildAddItemRequest(opts: {
  kind: "issue" | "draft";
  selectedCandidate: SyncedActivityCandidate | null;
  itemNum: number;
  title: string;
  body: string;
  statusFieldId?: string | undefined;
  resolvedOptionId: string;
}): { resolvedKind: "issue" | "pr" | "draft"; payload: Record<string, unknown> } {
  if (opts.kind === "issue") {
    const resolvedKind = opts.selectedCandidate?.type === "PR" ? "pr" : "issue";
    const fallbackTitle = opts.selectedCandidate?.title ?? `#${opts.itemNum}`;
    return {
      resolvedKind,
      payload: {
        kind: resolvedKind,
        number: opts.itemNum,
        title: fallbackTitle,
        status_field_id: opts.statusFieldId,
        status_option_id: opts.resolvedOptionId,
      },
    };
  }
  return {
    resolvedKind: "draft",
    payload: {
      kind: "draft",
      title: opts.title.trim(),
      body: opts.body.trim(),
      status_field_id: opts.statusFieldId,
      status_option_id: opts.resolvedOptionId,
    },
  };
}

function resolveContentTypeLabel(kind: "issue" | "pr" | "draft"): string {
  if (kind === "pr") return "PullRequest";
  if (kind === "issue") return "Issue";
  return "DraftIssue";
}

function buildFallbackCreatedItem(opts: {
  itemId: string;
  resolvedKind: "issue" | "pr" | "draft";
  itemNum: number;
  selectedCandidate: SyncedActivityCandidate | null;
  title: string;
  body: string;
  resolvedOptionId: string;
  columns: BoardStatusOption[];
}): CreatedItemPayload {
  const isEntity = opts.resolvedKind !== "draft";
  return {
    id: opts.itemId,
    type: opts.resolvedKind.toUpperCase(),
    content_type: resolveContentTypeLabel(opts.resolvedKind),
    content_number: isEntity ? opts.itemNum : undefined,
    title: isEntity ? opts.selectedCandidate?.title ?? `#${opts.itemNum}` : opts.title.trim(),
    body: isEntity ? undefined : opts.body.trim(),
    status_option_id: opts.resolvedOptionId || undefined,
    status_name: opts.columns.find((c) => c.id === opts.resolvedOptionId)?.name,
  };
}

/**
 * Dialog for adding a synced Issue/PR (via searchable picker or number fallback)
 * or a sanitized DraftIssue directly to a GitHub Projects v2 board.
 */
export function AddBoardItemDialog({
  open,
  onOpenChange,
  projectId,
  boardId,
  statusFieldId,
  columns,
  defaultOptionId,
  existingNumbers,
  onSuccess,
  onScopeError,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  boardId: string;
  statusFieldId?: string | undefined;
  columns: BoardStatusOption[];
  defaultOptionId?: string | undefined;
  existingNumbers?: number[] | undefined;
  onSuccess: (created?: CreatedItemPayload) => void;
  onScopeError: (code: string, message: string) => void;
}) {
  const [kind, setKind] = useState<"issue" | "draft">("draft");
  const [number, setNumber] = useState("");
  const [selectedCandidate, setSelectedCandidate] = useState<SyncedActivityCandidate | null>(null);
  const [pickerQuery, setPickerQuery] = useState("");
  const [candidates, setCandidates] = useState<SyncedActivityCandidate[]>([]);
  const [loadingCandidates, setLoadingCandidates] = useState(false);
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [optionId, setOptionId] = useState<string>(NO_COLUMN_VALUE);
  const [submitting, setSubmitting] = useState(false);

  const existingSet = useMemo(() => new Set(existingNumbers ?? []), [existingNumbers]);

  useEffect(() => {
    if (!open) {
      setNumber("");
      setSelectedCandidate(null);
      setPickerQuery("");
      setTitle("");
      setBody("");
      return;
    }
    const preferred = defaultOptionId && columns.some((c) => c.id === defaultOptionId)
      ? defaultOptionId
      : columns[0]?.id ?? NO_COLUMN_VALUE;
    setOptionId(preferred);
  }, [open, defaultOptionId, columns]);

  useEffect(() => {
    if (!open || kind !== "issue") return;
    let cancelled = false;
    setLoadingCandidates(true);
    void apiRequest<Array<{ id: string; type: "ISSUE" | "PR" | "COMMIT" | "CI"; title: string; state?: string }>>(`/api/v1/projects/${projectId}/activity?background=1`)
      .then((res) => {
        if (cancelled) return;
        const list = Array.isArray(res) ? res : [];
        const mapped: SyncedActivityCandidate[] = [];
        for (const entry of list) {
          if (entry.type !== "ISSUE" && entry.type !== "PR") continue;
          const num = parseCandidateNumber(entry);
          if (num <= 0 || existingSet.has(num)) continue;
          mapped.push({ ...entry, number: num });
        }
        setCandidates(mapped);
      })
      .catch(() => {
        if (!cancelled) setCandidates([]);
      })
      .finally(() => {
        if (!cancelled) setLoadingCandidates(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, kind, projectId, existingSet]);

  const filteredCandidates = useMemo(() => {
    const q = pickerQuery.trim().toLowerCase();
    if (!q) return candidates;
    return candidates.filter((c) => c.title.toLowerCase().includes(q) || String(c.number).includes(q));
  }, [candidates, pickerQuery]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const resolvedOptionId = optionId === NO_COLUMN_VALUE ? "" : optionId;
    const itemNum = selectedCandidate ? selectedCandidate.number : Number(number);
    if (kind === "issue" && (!Number.isFinite(itemNum) || itemNum <= 0)) {
      toast.error("Selecione uma issue/PR ou informe um número válido.");
      return;
    }
    setSubmitting(true);
    try {
      const { resolvedKind, payload } = buildAddItemRequest({
        kind, selectedCandidate, itemNum, title, body, statusFieldId, resolvedOptionId,
      });
      const res = await apiRequest<{ item_id: string; item?: CreatedItemPayload; initial_column_applied?: boolean }>(
        `/api/v1/projects/${projectId}/github/boards/${encodeURIComponent(boardId)}/items`,
        { method: "POST", body: JSON.stringify(payload) },
      );
      if (resolvedOptionId && res.initial_column_applied === false) {
        toast.warning("Item adicionado, mas não foi possível aplicar a coluna inicial.");
      } else {
        toast.success("Item adicionado ao quadro.");
      }
      const created = res.item ?? buildFallbackCreatedItem({
        itemId: res.item_id, resolvedKind, itemNum, selectedCandidate, title, body, resolvedOptionId, columns,
      });
      onOpenChange(false);
      onSuccess(created);
    } catch (err) {
      const errDetail = readErrorPayload(err);
      if (isScopeCode(errDetail.code) && errDetail.code) {
        onScopeError(errDetail.code, errDetail.message);
      }
      toast.error(errDetail.message);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-2rem)] max-w-xl max-h-[90vh] flex flex-col overflow-hidden p-5 sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12">
          <DialogTitle className="flex items-center gap-2">
            <Plus className="h-4 w-4 shrink-0 text-primary" />
            Adicionar item ao quadro
          </DialogTitle>
          <DialogDescription>
            Adicione uma issue/PR já sincronizada ou crie um rascunho direto no quadro do GitHub.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="flex min-h-0 min-w-0 w-full flex-1 flex-col gap-4 overflow-hidden">
          <div className="min-h-0 min-w-0 flex-1 space-y-4 overflow-y-auto overflow-x-hidden pr-0.5">
            <div className="grid w-full min-w-0 grid-cols-2 gap-2 rounded-lg border bg-secondary/40 p-1">
              <button
                type="button"
                onClick={() => setKind("draft")}
                className={cn("min-w-0 truncate rounded-md px-3 py-1.5 text-xs font-medium transition-colors", kind === "draft" ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground")}
              >
                Rascunho rápido
              </button>
              <button
                type="button"
                onClick={() => setKind("issue")}
                className={cn("min-w-0 truncate rounded-md px-3 py-1.5 text-xs font-medium transition-colors", kind === "issue" ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground")}
              >
                Issue / PR existente
              </button>
            </div>

            {kind === "issue" ? (
              <div className="min-w-0 w-full space-y-3">
                <div className="relative min-w-0 w-full">
                  <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
                  <Input
                    value={pickerQuery}
                    onChange={(e) => setPickerQuery(e.target.value)}
                    placeholder="Buscar issues ou PRs sincronizadas…"
                    className="h-10 w-full min-w-0 pl-8 text-base sm:h-8 sm:text-xs"
                  />
                </div>
                <div className="max-h-48 w-full min-w-0 space-y-1.5 overflow-y-auto overflow-x-hidden rounded-lg border bg-background/50 p-2">
                  {loadingCandidates ? (
                    <p className="py-4 text-center text-[11px] text-muted-foreground">Carregando itens sincronizados…</p>
                  ) : filteredCandidates.length === 0 ? (
                    <p className="py-4 text-center text-[11px] text-muted-foreground">Nenhum item sincronizado disponível fora do quadro.</p>
                  ) : (
                    filteredCandidates.map((cand) => {
                      const isSelected = selectedCandidate?.id === cand.id;
                      return (
                        <button
                          key={cand.id}
                          type="button"
                          title={cand.title}
                          onClick={() => {
                            setSelectedCandidate(isSelected ? null : cand);
                            setNumber(isSelected ? "" : String(cand.number));
                          }}
                          className={cn(
                            "flex w-full min-w-0 items-center gap-2 rounded-md border px-2.5 py-2 text-left text-xs transition-colors",
                            isSelected ? "border-primary bg-primary/10 text-foreground" : "border-transparent hover:bg-secondary/60",
                          )}
                        >
                          {cand.type === "PR" ? <GitPullRequest className="h-3.5 w-3.5 shrink-0 text-primary" /> : <Tag className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
                          <span className="min-w-0 flex-1 truncate font-medium" title={cand.title}>{cand.title}</span>
                          {isSelected && <Check className="h-3.5 w-3.5 shrink-0 text-primary" />}
                        </button>
                      );
                    })
                  )}
                </div>
                <div className="min-w-0 w-full space-y-1.5">
                  <Label htmlFor="board-issue-num" className="text-[11px] text-muted-foreground">Ou informe o número diretamente</Label>
                  <Input
                    id="board-issue-num"
                    type="number"
                    min={1}
                    value={number}
                    onChange={(e) => {
                      setNumber(e.target.value);
                      setSelectedCandidate(null);
                    }}
                    placeholder="Ex.: 42"
                    className="h-10 w-full min-w-0 text-base sm:h-8 sm:text-xs"
                  />
                </div>
              </div>
            ) : (
              <div className="min-w-0 w-full space-y-4">
                <div className="min-w-0 w-full space-y-2">
                  <Label htmlFor="board-draft-title">Título</Label>
                  <Input id="board-draft-title" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={120} placeholder="Ex.: Revisar documentação de deploy" required className="w-full min-w-0 text-base sm:text-sm" />
                </div>
                <div className="min-w-0 w-full space-y-2">
                  <Label htmlFor="board-draft-body">Descrição (opcional)</Label>
                  <Textarea id="board-draft-body" value={body} onChange={(e) => setBody(e.target.value)} maxLength={4000} rows={3} placeholder="Notas curtas exibidas em texto puro." className="w-full min-w-0 text-base sm:text-sm" />
                </div>
              </div>
            )}

            {columns.length > 0 && statusFieldId && (
              <div className="min-w-0 w-full space-y-2">
                <Label htmlFor="board-item-col">Coluna inicial</Label>
                <Select value={optionId} onValueChange={setOptionId}>
                  <SelectTrigger id="board-item-col" className="h-10 w-full min-w-0 bg-background text-base sm:h-9 sm:text-xs">
                    <SelectValue placeholder="Selecione uma coluna" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NO_COLUMN_VALUE}>Sem coluna definida</SelectItem>
                    {columns.map((c) => (
                      <SelectItem key={c.id} value={c.id}>{c.name}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}
          </div>

          <DialogFooter className="shrink-0 gap-2 sm:gap-0">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancelar</Button>
            <Button type="submit" disabled={submitting}>
              {submitting ? "Adicionando…" : "Adicionar"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
