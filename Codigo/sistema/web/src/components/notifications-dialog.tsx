import { useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Bell, Check, ClipboardCheck, Github, Trash2, X } from "lucide-react";
import { toast } from "sonner";
import { RoleBadge, showError } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { apiRequest, isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";

interface NotificationItem {
  id: string;
  project_id: string;
  project_name: string;
  repository: string;
  invited_by_name: string;
  role: Role;
  status: "PENDING" | "ACCEPTED" | "DECLINED";
  created_at: string;
}

interface NotificationsResponse {
  items: NotificationItem[];
  pending_count: number;
}

export function NotificationsBell({ proposalCount = 0, projectId }: { proposalCount?: number; projectId?: string | undefined }) {
  const { session, refreshProjects } = useDemo();
  const [open, setOpen] = useState(false);
  const [items, setItems] = useState<NotificationItem[]>([]);
  const [pendingCount, setPendingCount] = useState(0);
  const [busyId, setBusyId] = useState<string | null>(null);

  const loadNotifications = async () => {
    if (isMockMode || !session?.token) return;
    try {
      const res = await apiRequest<NotificationsResponse>("/api/v1/notifications");
      setItems(Array.isArray(res?.items) ? res.items : []);
      setPendingCount(typeof res?.pending_count === "number" ? res.pending_count : 0);
    } catch {
      // keep silent during background polling
    }
  };

  useEffect(() => {
    if (isMockMode || !session?.token) return;
    void loadNotifications();
    const timer = window.setInterval(() => {
      void loadNotifications();
    }, 15000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [session?.token]);

  const handleOpen = () => {
    setOpen(true);
    void loadNotifications();
  };

  const respond = async (item: NotificationItem, action: "accept" | "decline") => {
    setBusyId(item.id);
    try {
      await apiRequest(`/api/v1/notifications/${item.id}/respond`, {
        method: "POST",
        body: JSON.stringify({ action }),
      });
      if (action === "accept") {
        await refreshProjects();
        toast.success(`Você entrou no projeto ${item.repository}.`);
      } else {
        toast.success(`Convite para ${item.repository} recusado.`);
      }
      await loadNotifications();
    } catch (error) {
      showError(error);
    } finally {
      setBusyId(null);
    }
  };

  const deleteNotification = async (item: NotificationItem) => {
    setBusyId(item.id);
    try {
      await apiRequest(`/api/v1/notifications/${item.id}`, { method: "DELETE" });
      setItems((prev) => prev.filter((n) => n.id !== item.id));
      if (item.status === "PENDING") setPendingCount((c) => Math.max(0, c - 1));
      toast.success("Notificação removida.");
    } catch (error) {
      showError(error);
    } finally {
      setBusyId(null);
    }
  };

  const totalBadge = pendingCount + proposalCount;

  return (
    <>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="relative"
        aria-label="Notificações e convites"
        title="Notificações"
        onClick={handleOpen}
      >
        <Bell />
        {totalBadge > 0 && (
          <span className="absolute -right-0.5 -top-0.5 grid h-4 min-w-4 place-items-center rounded-full bg-destructive px-1 font-mono text-[9px] font-bold text-destructive-foreground ring-2 ring-background">
            {totalBadge > 9 ? "9+" : totalBadge}
          </span>
        )}
      </Button>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden rounded-xl p-5 sm:max-w-lg sm:p-6">
          <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
            <DialogTitle className="flex items-center gap-2 text-base">
              <Bell className="h-4 w-4 text-primary" />
              Notificações e convites
            </DialogTitle>
            <DialogDescription className="text-xs">
              Convites de projetos importados do GitHub aparecerão aqui para você aceitar ou recusar.
            </DialogDescription>
          </DialogHeader>

          <div className="min-h-0 min-w-0 flex-1 space-y-2.5 overflow-y-auto overflow-x-hidden pr-1">
            {projectId && proposalCount > 0 && (
              <Link
                to="/projects/$projectId/approvals"
                params={{ projectId }}
                onClick={() => setOpen(false)}
                className="flex items-center justify-between gap-3 rounded-lg border border-warning/35 bg-warning-soft/50 p-3 text-xs transition-colors hover:bg-warning-soft"
              >
                <div className="flex items-center gap-2">
                  <ClipboardCheck className="h-4 w-4 text-warning" />
                  <span><strong>{proposalCount}</strong> proposta{proposalCount > 1 ? "s" : ""} aguardando aprovação</span>
                </div>
                <span className="font-medium text-warning">Ver fila →</span>
              </Link>
            )}
            {items.length === 0 && !(projectId && proposalCount > 0) ? (
              <div className="rounded-lg border border-dashed p-6 text-center text-xs text-muted-foreground">
                Nenhuma notificação no momento.
              </div>
            ) : (
              items.map((item) => (
                <div key={item.id} className="rounded-lg border bg-card p-3.5">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5 text-xs font-semibold">
                        <Github className="h-3.5 w-3.5 shrink-0 text-primary" />
                        <span className="truncate font-mono">{item.repository}</span>
                      </div>
                      <p className="mt-1 text-[11px] leading-4 text-muted-foreground">
                        <strong className="text-foreground">{item.invited_by_name}</strong> convidou você para participar deste projeto.
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <RoleBadge role={item.role} />
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        className="h-7 w-7 text-muted-foreground hover:bg-danger-soft hover:text-destructive"
                        disabled={busyId === item.id}
                        aria-label="Apagar notificação"
                        title="Apagar notificação"
                        onClick={() => void deleteNotification(item)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  </div>

                  <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t pt-2.5">
                    {item.status === "PENDING" ? (
                      <div className="flex w-full justify-end gap-2">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={busyId === item.id}
                          onClick={() => void respond(item, "decline")}
                        >
                          <X className="h-3.5 w-3.5" />
                          Recusar
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          disabled={busyId === item.id}
                          onClick={() => void respond(item, "accept")}
                        >
                          <Check className="h-3.5 w-3.5" />
                          {busyId === item.id ? "Entrando…" : "Aceitar convite"}
                        </Button>
                      </div>
                    ) : (
                      <Badge variant="secondary" className="text-[10px]">
                        {item.status === "ACCEPTED" ? "Convite aceito" : "Convite recusado"}
                      </Badge>
                    )}
                  </div>
                </div>
              ))
            )}
          </div>
        </DialogContent>
      </Dialog>
    </>
  );
}
