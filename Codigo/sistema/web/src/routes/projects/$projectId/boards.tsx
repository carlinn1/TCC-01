import { useCallback, useEffect, useMemo, useState, type DragEvent } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { AlertTriangle, ExternalLink, Eye, FileText, GitPullRequest, GripVertical, Kanban, Link2, Plus, RefreshCw, Search, Settings, ShieldAlert, Tag } from "lucide-react";
import { toast } from "sonner";
import { ActivityDetailDialog, type ActivityDetailTarget } from "@/components/activity-detail-dialog";
import { BoardCardDialog } from "@/components/board-card-dialog";
import { BoardSettingsDialog } from "@/components/board-settings-dialog";
import {
  AddBoardItemDialog,
  CreateBoardDialog,
  LinkBoardDialog,
  extractBoardsReturnToPath,
  type BoardStatusOption,
  type CreatedBoardPayload,
  type CreatedItemPayload,
} from "@/components/boards-dialogs";
import { EmptyState, PageHeader } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ApiError, apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import { safeExternalUrl } from "@/lib/security-headers";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/projects/$projectId/boards")({
  component: BoardsPage,
});

export interface BoardItemDTO extends CreatedItemPayload {
  state?: string | undefined;
  html_url?: string | undefined;
  labels?: string[] | undefined;
}

function patchCardColumn(
  cur: BoardsResponse | null,
  boardId: string,
  itemId: string,
  optionId: string,
  statusName: string,
): BoardsResponse | null {
  if (!cur) return cur;
  return {
    ...cur,
    boards: cur.boards.map((b) =>
      b.id !== boardId
        ? b
        : { ...b, items: b.items.map((it) => (it.id === itemId ? { ...it, status_option_id: optionId, status_name: statusName } : it)) },
    ),
  };
}

export interface BoardDTO {
  id: string;
  number: number;
  title: string;
  url: string;
  closed: boolean;
  short_description?: string | undefined;
  status_field_id?: string | undefined;
  status_field_name?: string | undefined;
  columns: BoardStatusOption[];
  items: BoardItemDTO[];
  has_next_items: boolean;
}

interface BoardsResponse {
  name_with_owner: string;
  token_mode: "personal" | "integration_readonly";
  needs_project_scope: boolean;
  fallback_needs_project_scope: boolean;
  boards: BoardDTO[];
}

type CardTypeFilter = "ALL" | "ISSUE" | "PR" | "DRAFT";

const FILTER_LABELS: Record<CardTypeFilter, string> = {
  ALL: "Todos",
  ISSUE: "Issues",
  PR: "PRs",
  DRAFT: "Rascunhos",
};

const COLUMN_COLOR_DOT: Record<string, string> = {
  GRAY: "bg-slate-400",
  BLUE: "bg-sky-400",
  GREEN: "bg-emerald-400",
  YELLOW: "bg-amber-400",
  ORANGE: "bg-orange-400",
  RED: "bg-rose-400",
  PINK: "bg-pink-400",
  PURPLE: "bg-violet-400",
};

const COLUMN_COLOR_TOP: Record<string, string> = {
  GRAY: "border-t-slate-400/70",
  BLUE: "border-t-sky-400/70",
  GREEN: "border-t-emerald-400/70",
  YELLOW: "border-t-amber-400/70",
  ORANGE: "border-t-orange-400/70",
  RED: "border-t-rose-400/70",
  PINK: "border-t-pink-400/70",
  PURPLE: "border-t-violet-400/70",
};

function matchesCardFilter(item: BoardItemDTO, typeFilter: CardTypeFilter, query: string): boolean {
  if (typeFilter === "ISSUE" && item.content_type !== "Issue") return false;
  if (typeFilter === "PR" && item.content_type !== "PullRequest") return false;
  if (typeFilter === "DRAFT" && item.content_type !== "DraftIssue") return false;
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return item.title.toLowerCase().includes(q) || String(item.content_number ?? "").includes(q);
}

function CardTypeBadge({ item }: { item: BoardItemDTO }) {
  if (item.content_type === "PullRequest") {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-primary/10 px-1.5 py-0.5 font-mono text-[10px] font-medium text-primary">
        <GitPullRequest className="h-3 w-3" />
        PR #{item.content_number ?? "—"}
      </span>
    );
  }
  if (item.content_type === "DraftIssue") {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
        <FileText className="h-3 w-3" />
        Rascunho
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 rounded bg-secondary px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
      <Tag className="h-3 w-3" />
      Issue #{item.content_number ?? "—"}
    </span>
  );
}

export { extractBoardsReturnToPath };

function BoardsPage() {
  const { projectId } = Route.useParams();
  const { state, startOAuth } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);
  const role = project?.userRole;
  const isManager = role === "MANAGER";
  const isDeveloper = role === "DEVELOPER";
  const canWrite = isManager || isDeveloper;
  const isAuditor = !canWrite;

  const [data, setData] = useState<BoardsResponse | null>(null);
  const [selectedBoardId, setSelectedBoardId] = useState<string>("");
  const [loading, setLoading] = useState(!isMockMode);
  const [refreshing, setRefreshing] = useState(false);
  const [banner, setBanner] = useState<{ code: string; message: string } | null>(null);
  const [draggingItemId, setDraggingItemId] = useState<string | null>(null);
  const [dropColId, setDropColId] = useState<string | null>(null);
  const [cardQuery, setCardQuery] = useState("");
  const [cardTypeFilter, setCardTypeFilter] = useState<CardTypeFilter>("ALL");
  const [createOpen, setCreateOpen] = useState(false);
  const [linkOpen, setLinkOpen] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [selectedCardId, setSelectedCardId] = useState<string | null>(null);
  const [addDefaultColumnId, setAddDefaultColumnId] = useState<string | undefined>(undefined);
  const [activeTarget, setActiveTarget] = useState<ActivityDetailTarget | null>(null);

  const projectTasks = useMemo(
    () => state.tasks.filter((t) => t.projectId === projectId),
    [state.tasks, projectId],
  );
  const hasValidScenario = Boolean(project?.scenario && !project.scenario.isStale);

  const loadBoards = useCallback(
    async (opts?: { forceRefresh?: boolean; expectBoardId?: string; expectItemId?: string; preferBoardId?: string; silent?: boolean }) => {
      if (isMockMode) {
        setLoading(false);
        return;
      }
      const forceRefresh = Boolean(opts?.forceRefresh);
      if (!opts?.silent) {
        setRefreshing(forceRefresh);
        setLoading(!forceRefresh);
      }
      try {
        const params = new URLSearchParams();
        if (forceRefresh) params.set("refresh", "1");
        if (opts?.expectBoardId) params.set("expect_board_id", opts.expectBoardId);
        if (opts?.expectItemId) params.set("expect_item_id", opts.expectItemId);
        const qs = params.toString() ? `?${params.toString()}` : "";
        const res = await apiRequest<BoardsResponse>(`/api/v1/projects/${projectId}/github/boards${qs}`);
        setData((prev) => {
          if (opts?.expectBoardId && !res.boards.some((b) => b.id === opts.expectBoardId) && prev?.boards.some((b) => b.id === opts.expectBoardId)) {
            return prev;
          }
          if (
            opts?.expectItemId &&
            !res.boards.some((b) => b.items.some((it) => it.id === opts.expectItemId)) &&
            prev?.boards.some((b) => b.items.some((it) => it.id === opts.expectItemId))
          ) {
            return prev;
          }
          return res;
        });
        setBanner(null);
        const preferred = opts?.preferBoardId ?? opts?.expectBoardId ?? "";
        const firstBoardId = res.boards[0]?.id ?? "";
        setSelectedBoardId((prev) => {
          if (preferred && res.boards.some((b) => b.id === preferred)) return preferred;
          if (prev && (res.boards.some((b) => b.id === prev) || prev === preferred)) return prev;
          return firstBoardId;
        });
      } catch (err) {
        if (err instanceof ApiError) {
          setBanner({ code: err.code ?? "ERROR", message: err.message });
        } else {
          setBanner({ code: "ERROR", message: err instanceof Error ? err.message : "Falha ao carregar quadros." });
        }
      } finally {
        if (!opts?.silent) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [projectId],
  );

  useEffect(() => {
    setData(null);
    setSelectedBoardId("");
    setBanner(null);
    setCardQuery("");
    setCardTypeFilter("ALL");
    void loadBoards({ forceRefresh: false });
  }, [projectId, loadBoards]);

  const activeBoard = useMemo(
    () => data?.boards.find((b) => b.id === selectedBoardId) ?? data?.boards[0] ?? null,
    [data, selectedBoardId],
  );

  const existingBoardNumbers = useMemo(() => {
    if (!activeBoard) return [];
    return activeBoard.items
      .map((it) => it.content_number ?? 0)
      .filter((num) => num > 0);
  }, [activeBoard]);

  const handleBoardCreatedOrLinked = (created?: CreatedBoardPayload) => {
    if (!created) {
      void loadBoards({ forceRefresh: true });
      return;
    }
    const optimisticBoard: BoardDTO = {
      id: created.id,
      number: created.number,
      title: created.title,
      url: created.url,
      closed: Boolean(created.closed),
      columns: created.columns ?? [],
      items: [],
      has_next_items: false,
    };
    setData((cur) => {
      const base: BoardsResponse = cur ?? {
        name_with_owner: project?.repository ?? "",
        token_mode: "personal",
        needs_project_scope: false,
        fallback_needs_project_scope: false,
        boards: [],
      };
      const exists = base.boards.some((b) => b.id === optimisticBoard.id);
      return { ...base, boards: exists ? base.boards : [optimisticBoard, ...base.boards] };
    });
    setSelectedBoardId(optimisticBoard.id);
    void loadBoards({ forceRefresh: true, expectBoardId: optimisticBoard.id, preferBoardId: optimisticBoard.id, silent: true });
  };

  const handleItemAdded = (created?: CreatedItemPayload) => {
    if (!created || !activeBoard) {
      void loadBoards({ forceRefresh: true });
      return;
    }
    setData((cur) => {
      if (!cur) return cur;
      return {
        ...cur,
        boards: cur.boards.map((b) => {
          if (b.id !== activeBoard.id || b.items.some((it) => it.id === created.id)) return b;
          return { ...b, items: [...b.items, created] };
        }),
      };
    });
    void loadBoards({ forceRefresh: true, expectItemId: created.id, preferBoardId: activeBoard.id, silent: true });
  };

  const openAddDialogForColumn = (colId?: string) => {
    setAddDefaultColumnId(colId);
    setAddOpen(true);
  };

  const handleCardPatched = (updated: BoardItemDTO) => {
    if (!activeBoard) return;
    setData((cur) => {
      if (!cur) return cur;
      return { ...cur, boards: cur.boards.map((b) => (b.id !== activeBoard.id ? b : { ...b, items: b.items.map((it) => (it.id === updated.id ? updated : it)) })) };
    });
    void loadBoards({ forceRefresh: true, expectItemId: updated.id, preferBoardId: activeBoard.id, silent: true });
  };

  const handleCardRemoved = (itemId: string) => {
    if (!activeBoard) return;
    setData((cur) => {
      if (!cur) return cur;
      return { ...cur, boards: cur.boards.map((b) => (b.id !== activeBoard.id ? b : { ...b, items: b.items.filter((it) => it.id !== itemId) })) };
    });
    setSelectedCardId((prev) => (prev === itemId ? null : prev));
    void loadBoards({ forceRefresh: true, preferBoardId: activeBoard.id, silent: true });
  };

  const handleBoardMetaUpdated = (patch: { id: string; title: string; short_description?: string; closed?: boolean }) => {
    setData((cur) => {
      if (!cur) return cur;
      return {
        ...cur,
        boards: cur.boards.map((b) => (b.id !== patch.id ? b : { ...b, title: patch.title, short_description: patch.short_description ?? b.short_description, closed: patch.closed ?? b.closed })),
      };
    });
    void loadBoards({ forceRefresh: true, preferBoardId: patch.id, silent: true });
  };

  const handleBoardUnlinked = (boardId: string) => {
    setData((cur) => (!cur ? cur : { ...cur, boards: cur.boards.filter((b) => b.id !== boardId) }));
    setSelectedBoardId("");
    void loadBoards({ forceRefresh: true, silent: true });
  };

  const handleColumnsUpdated = (boardId: string, columns: BoardStatusOption[], remapOldToNewName: Record<string, string>) => {
    const newIdByLower = new Map<string, { id: string; name: string }>();
    for (const c of columns) {
      newIdByLower.set(c.name.trim().toLowerCase(), { id: c.id, name: c.name });
    }
    setData((cur) => {
      if (!cur) return cur;
      return {
        ...cur,
        boards: cur.boards.map((b) => {
          if (b.id !== boardId) return b;
          const items = b.items.map((it) => {
            const targetName = it.status_option_id ? remapOldToNewName[it.status_option_id] : undefined;
            const mapped = targetName ? newIdByLower.get(targetName.toLowerCase()) : undefined;
            return mapped ? { ...it, status_option_id: mapped.id, status_name: mapped.name } : it;
          });
          return { ...b, columns, items };
        }),
      };
    });
    void loadBoards({ forceRefresh: true, preferBoardId: boardId, silent: true });
  };

  const handleReconnect = () => {
    window.sessionStorage.setItem("tatica.oauth_return_to", `/projects/${projectId}/boards`);
    void startOAuth("github", "connect");
  };

  const handleScopeError = useCallback((code: string, message: string) => {
    setBanner({ code, message });
  }, []);

  const handleMoveItem = async (item: BoardItemDTO, targetOptionId: string) => {
    if (!activeBoard || !activeBoard.status_field_id || !canWrite) return;
    if ((item.status_option_id ?? "") === targetOptionId) return;
    const prevOptionId = item.status_option_id;
    const prevStatusName = item.status_name;
    const targetName = activeBoard.columns.find((c) => c.id === targetOptionId)?.name ?? "";

    setData((cur) => patchCardColumn(cur, activeBoard.id, item.id, targetOptionId, targetName));
    try {
      await apiRequest(
        `/api/v1/projects/${projectId}/github/boards/${encodeURIComponent(activeBoard.id)}/items/${encodeURIComponent(item.id)}/status`,
        {
          method: "PATCH",
          body: JSON.stringify({ field_id: activeBoard.status_field_id, option_id: targetOptionId }),
        },
      );
      toast.success(`Cartão movido para ${targetName || "nova coluna"}.`);
    } catch (err) {
      setData((cur) => patchCardColumn(cur, activeBoard.id, item.id, prevOptionId ?? "", prevStatusName ?? ""));
      const code = err instanceof ApiError ? err.code ?? "" : "";
      if (code === "INSUFFICIENT_SCOPES" || code === "GITHUB_ORG_POLICY_BLOCKED" || code === "GITHUB_PERMISSION_DENIED") {
        setBanner({ code, message: err instanceof Error ? err.message : "Permissão insuficiente no GitHub." });
      }
      toast.error(err instanceof Error ? err.message : "Não foi possível mover o cartão. Alteração revertida.");
    }
  };

  const onDropColumn = (e: DragEvent, colId: string) => {
    e.preventDefault();
    setDropColId(null);
    const id = draggingItemId || e.dataTransfer.getData("text/plain");
    setDraggingItemId(null);
    if (!id || !activeBoard) return;
    const item = activeBoard.items.find((it) => it.id === id);
    if (item) void handleMoveItem(item, colId);
  };

  const showReconnectBanner =
    canWrite &&
    (data?.needs_project_scope || banner?.code === "INSUFFICIENT_SCOPES" || banner?.code === "GITHUB_NOT_CONNECTED");
  const showAuditorFallbackWarning =
    isAuditor && (data?.fallback_needs_project_scope || banner?.code === "INSUFFICIENT_SCOPES");
  const boardExternalUrl = activeBoard ? safeExternalUrl(activeBoard.url) : null;
  const filteredItems = useMemo(
    () => (activeBoard ? activeBoard.items.filter((it) => matchesCardFilter(it, cardTypeFilter, cardQuery)) : []),
    [activeBoard, cardTypeFilter, cardQuery],
  );
  const ungroupedItems = filteredItems.filter((it) => !it.status_option_id);
  const isBlockingBanner =
    banner?.code === "GITHUB_ORG_POLICY_BLOCKED" ||
    banner?.code === "GITHUB_PERMISSION_DENIED" ||
    banner?.code === "RATE_LIMITED";

  const boardColumns: Array<BoardStatusOption & { isUngrouped?: boolean }> = activeBoard
    ? [
        ...(ungroupedItems.length > 0 ? [{ id: "__none__", name: "Sem status", color: "GRAY", isUngrouped: true }] : []),
        ...activeBoard.columns,
      ]
    : [];

  return (
    <div className="flex min-h-[calc(100vh-8rem)] flex-col space-y-4">
      <PageHeader
        eyebrow="Fluxo GitHub · Projects v2"
        title="Quadros Kanban"
        description="Acompanhe e mova itens sincronizados diretamente com a aba Projects do repositório no GitHub."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" variant="outline" size="sm" onClick={() => void loadBoards({ forceRefresh: true })} disabled={refreshing} className="gap-1.5">
              <RefreshCw className={cn("h-3.5 w-3.5", refreshing && "animate-spin")} />
              Atualizar
            </Button>
            {isManager && (
              <>
                <Button type="button" variant="outline" size="sm" onClick={() => setLinkOpen(true)} className="gap-1.5">
                  <Link2 className="h-3.5 w-3.5" />
                  Vincular existente
                </Button>
                <Button type="button" size="sm" onClick={() => setCreateOpen(true)} className="gap-1.5">
                  <Plus className="h-3.5 w-3.5" />
                  Criar quadro no GitHub
                </Button>
              </>
            )}
          </div>
        }
      />

      {showReconnectBanner && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-warning/40 bg-warning-soft px-4 py-3 text-xs" role="alert">
          <div className="flex items-start gap-2.5">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-warning" />
            <div>
              <div className="font-semibold text-foreground">Permissão de Projects necessária</div>
              <p className="mt-0.5 text-muted-foreground">
                Sua conexão atual com o GitHub ainda não possui o escopo <code className="rounded bg-background/70 px-1 font-mono">project</code> para criar ou mover quadros.
              </p>
            </div>
          </div>
          <Button type="button" size="sm" onClick={handleReconnect}>
            Reconectar GitHub com permissão de Projects
          </Button>
        </div>
      )}

      {showAuditorFallbackWarning && (
        <div className="flex items-start gap-2.5 rounded-xl border border-warning/40 bg-warning-soft px-4 py-3 text-xs text-muted-foreground" role="alert">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" />
          <span>O gestor deste projeto precisa reconectar o GitHub com permissão de Projects para liberar a leitura do quadro.</span>
        </div>
      )}

      {banner && isBlockingBanner && (
        <div className="flex items-start gap-2.5 rounded-xl border border-destructive/40 bg-danger-soft px-4 py-3 text-xs text-destructive" role="alert">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          <span>{banner.message}</span>
        </div>
      )}

      {loading ? (
        <div className="rounded-xl border bg-card p-10 text-center text-xs text-muted-foreground">Carregando quadros do GitHub Projects…</div>
      ) : !activeBoard ? (
        <EmptyState
          icon={<Kanban className="h-6 w-6" />}
          title="Nenhum quadro vinculado"
          description={isManager ? "Crie um novo quadro Kanban no GitHub ou vincule um quadro existente a este repositório." : "Nenhum quadro do GitHub Projects está vinculado a este repositório no momento."}
          action={
            isManager ? (
              <Button type="button" onClick={() => setCreateOpen(true)} className="gap-1.5">
                <Plus className="h-4 w-4" />
                Criar quadro no GitHub
              </Button>
            ) : undefined
          }
        />
      ) : (
        <>
          <div className="flex min-w-0 flex-col gap-3 rounded-xl border bg-card px-3.5 py-3 sm:px-4 lg:flex-row lg:items-center lg:justify-between">
            <div className="flex min-w-0 flex-wrap items-center gap-2 sm:gap-3">
              <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">Quadro</span>
              <Select value={activeBoard.id} onValueChange={setSelectedBoardId}>
                <SelectTrigger size="sm" aria-label="Selecionar quadro" className="h-10 min-w-0 flex-1 bg-background text-base font-medium sm:h-8 sm:w-auto sm:min-w-[200px] sm:flex-none sm:text-xs">
                  <SelectValue placeholder="Selecione um quadro" />
                </SelectTrigger>
                <SelectContent>
                  {data?.boards.map((b) => (
                    <SelectItem key={b.id} value={b.id}>#{b.number} · {b.title}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {isManager && (
                <Button type="button" variant="outline" size="icon" className="h-10 w-10 shrink-0 sm:h-8 sm:w-8" aria-label="Configurar quadro" title="Configurar quadro" onClick={() => setSettingsOpen(true)}>
                  <Settings className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
                </Button>
              )}
              {boardExternalUrl && (
                <a href={boardExternalUrl} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-xs text-primary hover:underline">
                  Abrir no GitHub <ExternalLink className="h-3 w-3" />
                </a>
              )}
              {isAuditor && (
                <span className="rounded-full bg-secondary px-2 py-0.5 text-[10px] font-medium text-muted-foreground">Somente leitura</span>
              )}
            </div>

            <div className="flex min-w-0 flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
              <div className="flex flex-wrap gap-1 rounded-lg border bg-background/60 p-0.5">
                {(Object.keys(FILTER_LABELS) as CardTypeFilter[]).map((key) => (
                  <Button
                    key={key}
                    type="button"
                    size="sm"
                    variant={cardTypeFilter === key ? "default" : "ghost"}
                    className="h-8 flex-1 px-2 text-[11px] sm:h-7 sm:flex-none sm:px-2.5"
                    onClick={() => setCardTypeFilter(key)}
                  >
                    {FILTER_LABELS[key]}
                  </Button>
                ))}
              </div>
              <div className="relative w-full min-w-0 sm:w-52">
                <Search className="pointer-events-none absolute left-2.5 top-3 h-3.5 w-3.5 text-muted-foreground sm:top-2" />
                <Input
                  value={cardQuery}
                  onChange={(e) => setCardQuery(e.target.value)}
                  placeholder="Buscar cartão…"
                  className="h-10 w-full min-w-0 bg-background pl-8 text-base sm:h-8 sm:text-xs"
                />
              </div>
              {canWrite && (
                <Button type="button" size="sm" variant="outline" onClick={() => openAddDialogForColumn(undefined)} className="h-10 w-full gap-1.5 sm:h-8 sm:w-auto">
                  <Plus className="h-3.5 w-3.5" />
                  Adicionar item
                </Button>
              )}
            </div>
          </div>

          <div className="flex gap-1.5 overflow-x-auto pb-1 md:hidden" aria-label="Atalhos de coluna">
            {boardColumns.map((col) => (
              <a
                key={col.id}
                href={`#kanban-col-${encodeURIComponent(col.id)}`}
                className="inline-flex shrink-0 items-center gap-1.5 rounded-full border bg-card px-3 py-1.5 text-[11px] font-medium text-foreground"
              >
                <span className={cn("h-2 w-2 rounded-full", COLUMN_COLOR_DOT[col.color ?? ""] ?? "bg-emerald-400")} />
                <span>{col.name}</span>
              </a>
            ))}
          </div>

          <div className="scrollbar-subtle flex flex-1 snap-x snap-mandatory gap-4 overflow-x-auto pb-4">
            {boardColumns.map((col) => {
              const colItems = col.isUngrouped ? ungroupedItems : filteredItems.filter((it) => it.status_option_id === col.id);
              const isDropTarget = dropColId === col.id && !col.isUngrouped;
              const dotClass = COLUMN_COLOR_DOT[col.color ?? ""] ?? "bg-emerald-400";
              const topClass = COLUMN_COLOR_TOP[col.color ?? ""] ?? "border-t-emerald-500/40";

              return (
                <section
                  key={col.id}
                  id={`kanban-col-${encodeURIComponent(col.id)}`}
                  aria-label={`Coluna ${col.name}`}
                  onDragOver={(e) => {
                    if (!canWrite || col.isUngrouped) return;
                    e.preventDefault();
                    setDropColId(col.id);
                  }}
                  onDragLeave={(e) => {
                    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
                    setDropColId(null);
                  }}
                  onDrop={(e) => {
                    if (!canWrite || col.isUngrouped) return;
                    onDropColumn(e, col.id);
                  }}
                  className={cn(
                    "flex min-h-[420px] w-[86vw] shrink-0 snap-center flex-col rounded-xl border border-t-2 bg-card/60 p-3 transition-colors sm:w-[320px] md:min-h-[calc(100vh-23rem)] lg:w-auto lg:min-w-[300px] lg:flex-1",
                    topClass,
                    isDropTarget && "border-emerald-500/60 bg-emerald-500/5 ring-1 ring-emerald-500/40",
                  )}
                >
                  <div className="mb-3 flex items-center justify-between px-1">
                    <div className="flex items-center gap-2">
                      <span className={cn("h-2.5 w-2.5 rounded-full", dotClass)} aria-hidden="true" />
                      <h2 className="text-xs font-semibold tracking-tight text-foreground">{col.name}</h2>
                    </div>
                    <span className="rounded-full border bg-background/80 px-2 py-0.5 font-mono text-[10px] font-medium text-muted-foreground tabular-nums">
                      {colItems.length}
                    </span>
                  </div>

                  <div className="flex-1 space-y-2.5">
                    {colItems.length === 0 ? (
                      <div
                        className={cn(
                          "flex min-h-28 items-center justify-center rounded-lg border border-dashed px-4 py-6 text-center text-[11px] text-muted-foreground transition-colors",
                          isDropTarget && "border-emerald-500/60 bg-emerald-500/5 text-primary",
                        )}
                      >
                        {canWrite && !col.isUngrouped ? "Arraste um cartão para cá" : "Nenhum cartão nesta coluna"}
                      </div>
                    ) : (
                      colItems.map((item) => {
                        const matchedTask = projectTasks.find(
                          (t) => (item.task_id && t.id === item.task_id) || (item.content_type === "Issue" && item.content_number && t.externalKey === `#${item.content_number}`),
                        );
                        const progress = item.has_task ? item.progress ?? 0 : matchedTask?.progress;
                        const tO = item.has_task ? item.t_o : matchedTask?.optimistic;
                        const tM = item.has_task ? item.t_m : matchedTask?.mostLikely;
                        const tP = item.has_task ? item.t_p : matchedTask?.pessimistic;
                        const needsEst = Boolean(item.needs_estimate);
                        const ic = hasValidScenario && matchedTask ? matchedTask.criticalityIndex : undefined;
                        const safeUrl = safeExternalUrl(item.html_url);
                        const isIssueOrPr = item.content_type === "Issue" || item.content_type === "PullRequest";
                        const isReadableEntity = isIssueOrPr && Boolean(item.content_number);
                        const hasPertRange = tO !== undefined && tM !== undefined && tP !== undefined;
                        const hasCardMetrics = progress !== undefined || hasPertRange || ic !== undefined || needsEst;
                        const canMoveCard = canWrite && Boolean(activeBoard.status_field_id) && activeBoard.columns.length > 0;
                        const detailTargetType = item.content_type === "PullRequest" ? "PR" : "ISSUE";
                        const isDragging = draggingItemId === item.id;

                        return (
                          <article
                            key={item.id}
                            draggable={canMoveCard}
                            onDragStart={(e) => {
                              setDraggingItemId(item.id);
                              e.dataTransfer.setData("text/plain", item.id);
                            }}
                            onDragEnd={() => {
                              setDraggingItemId(null);
                              setDropColId(null);
                            }}
                            className={cn(
                              "group rounded-lg border bg-background p-3 shadow-xs transition-all hover:border-primary/50 hover:shadow-md",
                              canMoveCard && "cursor-grab active:cursor-grabbing",
                              isDragging && "border-primary opacity-60 shadow-lg ring-1 ring-primary/40",
                            )}
                          >
                            <div className="flex items-start justify-between gap-2">
                              <div className="flex items-center gap-1.5">
                                {canMoveCard && (
                                  <GripVertical className="h-3.5 w-3.5 shrink-0 text-muted-foreground/50 transition-colors group-hover:text-muted-foreground" aria-hidden="true" />
                                )}
                                <CardTypeBadge item={item} />
                              </div>
                              <div className="flex items-center gap-0.5">
                                {isReadableEntity ? (
                                  <button
                                    type="button"
                                    onClick={() => setActiveTarget({ type: detailTargetType, ref: String(item.content_number), title: item.title })}
                                    className="rounded p-1 text-muted-foreground hover:bg-secondary hover:text-foreground"
                                    aria-label={`Ler detalhes de ${item.title}`}
                                  >
                                    <Eye className="h-3.5 w-3.5" />
                                  </button>
                                ) : null}
                                {safeUrl && (
                                  <a href={safeUrl} target="_blank" rel="noopener noreferrer" className="rounded p-1 text-muted-foreground hover:bg-secondary hover:text-primary" aria-label={`Abrir ${item.title} no GitHub`}>
                                    <ExternalLink className="h-3.5 w-3.5" />
                                  </a>
                                )}
                              </div>
                            </div>

                            <button
                              type="button"
                              onClick={() => setSelectedCardId(item.id)}
                              className="mt-2 block w-full text-left focus:outline-hidden"
                              aria-label={`Abrir cartão ${item.title}`}
                            >
                              <h3 className="text-[13px] font-medium leading-snug text-foreground group-hover:text-primary">{item.title || "Sem título"}</h3>
                              {item.content_type === "DraftIssue" && item.body && (
                                <p className="mt-1.5 line-clamp-2 whitespace-pre-wrap text-[11px] leading-relaxed text-muted-foreground">{item.body}</p>
                              )}
                            </button>

                            {hasCardMetrics && (
                              <div className="mt-2.5 flex flex-wrap gap-1 font-mono text-[9px]">
                                {progress !== undefined && (
                                  <span className="rounded bg-secondary px-1.5 py-0.5 text-foreground tabular-nums">c_i {Math.round(progress * 100)}%</span>
                                )}
                                {needsEst ? (
                                  <span className="rounded bg-warning-soft px-1.5 py-0.5 text-warning">Sem PERT</span>
                                ) : hasPertRange ? (
                                  <span className="rounded bg-secondary px-1.5 py-0.5 text-muted-foreground tabular-nums">{tO}/{tM}/{tP}</span>
                                ) : null}
                                {ic !== undefined && ic > 0 && (
                                  <span className="rounded bg-primary/15 px-1.5 py-0.5 text-primary tabular-nums">IC {Math.round(ic * 100)}%</span>
                                )}
                              </div>
                            )}

                            {canMoveCard && (
                              <div className="mt-3 flex items-center justify-end border-t border-border/60 pt-2">
                                <Select
                                  value={item.status_option_id || undefined}
                                  onValueChange={(val) => {
                                    if (val) void handleMoveItem(item, val);
                                  }}
                                >
                                  <SelectTrigger
                                    size="sm"
                                    aria-label={`Mover ${item.title} para coluna`}
                                    className="h-7 w-full bg-card/80 px-2 text-[11px]"
                                  >
                                    <SelectValue placeholder="Mover para…" />
                                  </SelectTrigger>
                                  <SelectContent>
                                    {activeBoard.columns.map((target) => (
                                      <SelectItem key={target.id} value={target.id}>{target.name}</SelectItem>
                                    ))}
                                  </SelectContent>
                                </Select>
                              </div>
                            )}
                          </article>
                        );
                      })
                    )}
                  </div>

                  {canWrite && !col.isUngrouped && (
                    <button
                      type="button"
                      onClick={() => openAddDialogForColumn(col.id)}
                      className="mt-3 flex h-8 w-full items-center justify-center gap-1.5 rounded-lg border border-dashed border-border/70 text-[11px] font-medium text-muted-foreground transition-colors hover:border-primary/50 hover:bg-primary/5 hover:text-primary"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      Adicionar item
                    </button>
                  )}
                </section>
              );
            })}
          </div>

          {activeBoard.has_next_items && (
            <div className="flex items-center justify-between rounded-lg border bg-card/50 px-4 py-2 text-[11px] text-muted-foreground">
              <span>Exibindo os primeiros 100 itens deste quadro.</span>
              {boardExternalUrl && (
                <a href={boardExternalUrl} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-primary hover:underline">
                  Ver todos no GitHub <ExternalLink className="h-3 w-3" />
                </a>
              )}
            </div>
          )}
        </>
      )}

      {isManager && (
        <>
          <CreateBoardDialog open={createOpen} onOpenChange={setCreateOpen} projectId={projectId} onSuccess={handleBoardCreatedOrLinked} onScopeError={handleScopeError} />
          <LinkBoardDialog open={linkOpen} onOpenChange={setLinkOpen} projectId={projectId} onSuccess={handleBoardCreatedOrLinked} onScopeError={handleScopeError} />
        </>
      )}
      {canWrite && activeBoard && (
        <AddBoardItemDialog
          open={addOpen}
          onOpenChange={setAddOpen}
          projectId={projectId}
          boardId={activeBoard.id}
          statusFieldId={activeBoard.status_field_id}
          columns={activeBoard.columns}
          defaultOptionId={addDefaultColumnId}
          existingNumbers={existingBoardNumbers}
          onSuccess={handleItemAdded}
          onScopeError={handleScopeError}
        />
      )}
      <BoardCardDialog
        open={Boolean(selectedCardId)}
        onOpenChange={(o) => {
          if (!o) setSelectedCardId(null);
        }}
        projectId={projectId}
        boardId={activeBoard?.id ?? ""}
        item={activeBoard?.items.find((it) => it.id === selectedCardId) ?? null}
        columns={activeBoard?.columns ?? []}
        statusFieldId={activeBoard?.status_field_id}
        canWrite={canWrite}
        totalFloat={projectTasks.find((t) => t.id === activeBoard?.items.find((it) => it.id === selectedCardId)?.task_id)?.totalFloat}
        criticalityIndex={hasValidScenario ? projectTasks.find((t) => t.id === activeBoard?.items.find((it) => it.id === selectedCardId)?.task_id)?.criticalityIndex : undefined}
        onMoveColumn={(it, opt) => void handleMoveItem(it, opt)}
        onItemPatched={handleCardPatched}
        onItemRemoved={handleCardRemoved}
        onOpenActivityDetail={(it) => {
          if (it.content_number) {
            setActiveTarget({ type: it.content_type === "PullRequest" ? "PR" : "ISSUE", ref: String(it.content_number), title: it.title });
          }
        }}
        onScopeError={handleScopeError}
      />
      {isManager && (
        <BoardSettingsDialog
          open={settingsOpen}
          onOpenChange={setSettingsOpen}
          projectId={projectId}
          board={activeBoard}
          onBoardUpdated={handleBoardMetaUpdated}
          onBoardUnlinked={handleBoardUnlinked}
          onColumnsUpdated={handleColumnsUpdated}
          onScopeError={handleScopeError}
        />
      )}
      <ActivityDetailDialog projectId={projectId} target={activeTarget} onClose={() => setActiveTarget(null)} />
    </div>
  );
}
