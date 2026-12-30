import { useEffect, useState, type FormEvent } from "react";
import { AlertTriangle, ArrowDown, ArrowUp, Plus, Save, Settings, Trash2, Unlink } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import type { BoardDTO } from "@/routes/projects/$projectId/boards";
import type { BoardStatusOption } from "@/components/boards-dialogs";
import { ApiError, apiRequest } from "@/lib/api-client";
import { cn } from "@/lib/utils";

const STATUS_COLORS = ["GRAY", "BLUE", "GREEN", "YELLOW", "ORANGE", "RED", "PINK", "PURPLE"] as const;

interface EditableColumn {
  key: string;
  previous_id?: string | undefined;
  previous_name?: string | undefined;
  name: string;
  color: string;
  description?: string | undefined;
  count: number;
}

interface BoardSettingsDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  board: BoardDTO | null;
  onBoardUpdated: (patch: { id: string; title: string; short_description?: string; closed?: boolean }) => void;
  onBoardUnlinked: (boardId: string) => void;
  onColumnsUpdated: (boardId: string, columns: BoardStatusOption[], remapOldToNewName: Record<string, string>) => void;
  onScopeError: (code: string, message: string) => void;
}

function reportErr(err: unknown, onScopeError: (code: string, message: string) => void) {
  if (err instanceof ApiError && err.code) {
    if (err.code === "INSUFFICIENT_SCOPES" || err.code === "GITHUB_ORG_POLICY_BLOCKED" || err.code === "GITHUB_PERMISSION_DENIED") {
      onScopeError(err.code, err.message);
    }
  }
  toast.error(err instanceof Error ? err.message : "Falha ao salvar configuração.");
}

/**
 * Manager-only modal for renaming/closing/unlinking a GitHub Projects v2 board
 * and customizing Status columns while automatically preserving card assignments.
 */
export function BoardSettingsDialog({
  open,
  onOpenChange,
  projectId,
  board,
  onBoardUpdated,
  onBoardUnlinked,
  onColumnsUpdated,
  onScopeError,
}: BoardSettingsDialogProps) {
  const [tab, setTab] = useState<"general" | "columns">("general");
  const [title, setTitle] = useState("");
  const [desc, setDesc] = useState("");
  const [cols, setCols] = useState<EditableColumn[]>([]);
  const [saving, setSaving] = useState(false);
  const [confirmAction, setConfirmAction] = useState<"unlink" | "close" | null>(null);

  const boardId = board?.id;
  useEffect(() => {
    if (!board || !open) return;
    setTab("general");
    setTitle(board.title);
    setDesc(board.short_description ?? "");
    setConfirmAction(null);
    setCols(
      board.columns.map((c) => ({
        key: c.id,
        previous_id: c.id,
        previous_name: c.name,
        name: c.name,
        color: (c.color || "GRAY").toUpperCase(),
        description: c.description ?? "",
        count: board.items.filter((it) => it.status_option_id === c.id).length,
      })),
    );
    // Reset only when opening the modal or switching boards (prevents background refresh wipe).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [boardId, open]);

  if (!board) return null;
  const encodedBoard = encodeURIComponent(board.id);

  const handleSaveGeneral = async (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) return;
    setSaving(true);
    try {
      await apiRequest(`/api/v1/projects/${projectId}/github/boards/${encodedBoard}`, {
        method: "PATCH",
        body: JSON.stringify({ title: title.trim(), short_description: desc.trim() }),
      });
      onBoardUpdated({ id: board.id, title: title.trim(), short_description: desc.trim() });
      toast.success("Configurações do quadro salvas.");
    } catch (err) {
      reportErr(err, onScopeError);
    } finally {
      setSaving(false);
    }
  };

  const handleConfirmDanger = async () => {
    if (!confirmAction) return;
    setSaving(true);
    try {
      if (confirmAction === "unlink") {
        await apiRequest(`/api/v1/projects/${projectId}/github/boards/${encodedBoard}/unlink`, { method: "POST" });
        onBoardUnlinked(board.id);
        onOpenChange(false);
        toast.success("Quadro desvinculado do repositório.");
      } else {
        await apiRequest(`/api/v1/projects/${projectId}/github/boards/${encodedBoard}`, {
          method: "PATCH",
          body: JSON.stringify({ closed: true }),
        });
        onBoardUpdated({ id: board.id, title: board.title, closed: true });
        onOpenChange(false);
        toast.success("Quadro fechado no GitHub Projects.");
      }
    } catch (err) {
      reportErr(err, onScopeError);
    } finally {
      setSaving(false);
      setConfirmAction(null);
    }
  };

  const moveCol = (idx: number, delta: number) => {
    const next = idx + delta;
    if (next < 0 || next >= cols.length) return;
    setCols((cur) => {
      const copy = [...cur];
      const moved = copy[idx]!;
      copy[idx] = copy[next]!;
      copy[next] = moved;
      return copy;
    });
  };

  const addCol = () => {
    setCols((cur) => [...cur, { key: `new-${Date.now()}-${cur.length}`, name: "", color: "BLUE", count: 0 }]);
  };

  const handleSaveColumns = async (e: FormEvent) => {
    e.preventDefault();
    if (cols.length === 0 || cols.some((c) => !c.name.trim())) {
      toast.error("Mantenha ao menos uma coluna e preencha todos os nomes.");
      return;
    }
    setSaving(true);
    try {
      const res = await apiRequest<{ columns: BoardStatusOption[]; restored_items: number; restore_errors: number }>(
        `/api/v1/projects/${projectId}/github/boards/${encodedBoard}/columns`,
        {
          method: "PATCH",
          body: JSON.stringify({
            columns: cols.map((c) => ({
              previous_id: c.previous_id,
              previous_name: c.previous_name,
              name: c.name.trim(),
              color: c.color,
              description: c.description ?? "",
            })),
          }),
        },
      );
      const remap: Record<string, string> = {};
      for (const c of cols) {
        if (c.previous_id) remap[c.previous_id] = c.name.trim();
      }
      onColumnsUpdated(board.id, res.columns, remap);
      onOpenChange(false);
      if (res.restore_errors > 0) {
        toast.warning(`Colunas salvas (${res.restored_items} cartões preservados; ${res.restore_errors} precisam de revisão).`);
      } else {
        toast.success(`Colunas atualizadas (${res.restored_items} cartões preservados).`);
      }
    } catch (err) {
      reportErr(err, onScopeError);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-2rem)] max-w-lg max-h-[90vh] flex flex-col overflow-hidden p-5 sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12">
          <DialogTitle className="flex items-center gap-2">
            <Settings className="h-4 w-4 shrink-0 text-primary" /> Configurar quadro
          </DialogTitle>
          <DialogDescription>Ajuste dados gerais, colunas de Status ou gerencie o vínculo com o repositório.</DialogDescription>
        </DialogHeader>
        <div className="min-h-0 min-w-0 flex-1 space-y-4 overflow-y-auto overflow-x-hidden pr-0.5">

        <div className="grid grid-cols-2 gap-1 rounded-lg border bg-secondary/40 p-1">
          <button type="button" onClick={() => setTab("general")} className={cn("rounded-md px-3 py-1.5 text-xs font-medium", tab === "general" ? "bg-background text-foreground shadow-xs" : "text-muted-foreground")}>
            Geral
          </button>
          <button type="button" onClick={() => setTab("columns")} className={cn("rounded-md px-3 py-1.5 text-xs font-medium", tab === "columns" ? "bg-background text-foreground shadow-xs" : "text-muted-foreground")}>
            Colunas (Status)
          </button>
        </div>

        {tab === "general" ? (
          <div className="space-y-4">
            <form onSubmit={handleSaveGeneral} className="space-y-3">
              <div className="space-y-1.5">
                <Label htmlFor="board-cfg-title" className="text-xs">Título do quadro</Label>
                <Input id="board-cfg-title" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={120} required className="text-base sm:text-xs" />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="board-cfg-desc" className="text-xs">Descrição curta</Label>
                <Textarea id="board-cfg-desc" value={desc} onChange={(e) => setDesc(e.target.value)} maxLength={300} rows={3} className="text-base sm:text-xs" />
              </div>
              <div className="flex justify-end">
                <Button type="submit" size="sm" disabled={saving || !title.trim()} className="gap-1.5">
                  <Save className="h-3.5 w-3.5" /> {saving ? "Salvando…" : "Salvar"}
                </Button>
              </div>
            </form>

            <div className="space-y-2 rounded-lg border border-destructive/30 bg-danger-soft/40 p-3">
              <div className="flex items-center gap-1.5 text-xs font-semibold text-destructive">
                <AlertTriangle className="h-3.5 w-3.5" /> Zona de cuidado
              </div>
              {confirmAction ? (
                <div className="space-y-2 text-xs">
                  <p className="text-foreground/80">
                    {confirmAction === "unlink"
                      ? "Desvincular remove este quadro da aba Projects do repositório (ele continua existindo no GitHub)."
                      : "Fechar este quadro arquiva sua operação no GitHub Projects."}
                  </p>
                  <div className="flex justify-end gap-2">
                    <Button type="button" size="sm" variant="outline" onClick={() => setConfirmAction(null)}>Cancelar</Button>
                    <Button type="button" size="sm" variant="destructive" onClick={() => void handleConfirmDanger()} disabled={saving}>
                      {confirmAction === "unlink" ? "Confirmar desvinculação" : "Confirmar fechamento"}
                    </Button>
                  </div>
                </div>
              ) : (
                <div className="flex flex-wrap gap-2">
                  <Button type="button" size="sm" variant="outline" onClick={() => setConfirmAction("unlink")} className="gap-1.5 text-xs">
                    <Unlink className="h-3.5 w-3.5" /> Desvincular do repositório
                  </Button>
                  <Button type="button" size="sm" variant="ghost" onClick={() => setConfirmAction("close")} className="text-xs text-destructive hover:bg-danger-soft">
                    Fechar quadro
                  </Button>
                </div>
              )}
            </div>
          </div>
        ) : (
          <form onSubmit={handleSaveColumns} className="space-y-3">
            {!board.status_field_id ? (
              <p className="rounded-lg border border-dashed p-4 text-center text-xs text-muted-foreground">Este quadro não possui campo de seleção única Status.</p>
            ) : (
              <>
                <div className="max-h-64 min-w-0 space-y-2 overflow-y-auto overflow-x-hidden pr-1">
                  {cols.map((col, idx) => (
                    <div key={col.key} className="flex flex-wrap items-center gap-1.5 rounded-lg border bg-background/60 p-2 sm:flex-nowrap">
                      <Select value={col.color} onValueChange={(val) => setCols((cur) => cur.map((c, i) => (i === idx ? { ...c, color: val } : c)))}>
                        <SelectTrigger size="sm" aria-label={`Cor da coluna ${col.name || idx + 1}`} className="h-8 w-24 shrink-0 text-[11px]">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {STATUS_COLORS.map((clr) => (
                            <SelectItem key={clr} value={clr}>{clr}</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                      <Input
                        value={col.name}
                        onChange={(e) => setCols((cur) => cur.map((c, i) => (i === idx ? { ...c, name: e.target.value } : c)))}
                        placeholder="Nome da coluna"
                        maxLength={50}
                        className="h-10 min-w-0 flex-1 basis-full text-base sm:h-8 sm:basis-auto sm:text-xs"
                        required
                      />
                      <button type="button" onClick={() => moveCol(idx, -1)} disabled={idx === 0} aria-label="Mover coluna para cima" className="shrink-0 rounded p-1 text-muted-foreground hover:bg-secondary disabled:opacity-30">
                        <ArrowUp className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" onClick={() => moveCol(idx, 1)} disabled={idx === cols.length - 1} aria-label="Mover coluna para baixo" className="shrink-0 rounded p-1 text-muted-foreground hover:bg-secondary disabled:opacity-30">
                        <ArrowDown className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          if (col.count > 0) {
                            toast.warning(`Esta coluna possui ${col.count} cartão(ões) que ficarão sem status.`);
                          }
                          setCols((cur) => cur.filter((_, i) => i !== idx));
                        }}
                        disabled={cols.length <= 1}
                        aria-label={`Remover coluna ${col.name}`}
                        className="shrink-0 rounded p-1 text-muted-foreground hover:bg-danger-soft hover:text-destructive disabled:opacity-30"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  ))}
                </div>
                <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
                  <Button type="button" size="sm" variant="outline" onClick={addCol} className="gap-1.5 text-xs">
                    <Plus className="h-3.5 w-3.5" /> Nova coluna
                  </Button>
                  <Button type="submit" size="sm" disabled={saving} className="gap-1.5">
                    <Save className="h-3.5 w-3.5" /> {saving ? "Aplicando…" : "Salvar colunas"}
                  </Button>
                </div>
              </>
            )}
          </form>
        )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
