import { AlertOctagon, ExternalLink } from "lucide-react";
import type { CiFailureAlert } from "@/lib/demo-types";
import { formatDateTime } from "@/lib/format";
import { safeExternalUrl } from "@/lib/security-headers";

/**
 * Lista compacta e responsiva de falhas recentes de CI (`project_events.event_type = CI_FAILURE`).
 * Renderiza em texto puro com `safeExternalUrl` (sem `style` inline nem HTML injetado).
 */
export function CiFailureAlerts({ alerts }: { alerts: CiFailureAlert[] }) {
  if (alerts.length === 0) return null;

  return (
    <section
      aria-label="Alertas recentes de CI"
      className="mb-5 min-w-0 rounded-xl border border-destructive/25 bg-danger-soft/60 p-4"
    >
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 className="flex min-w-0 items-center gap-2 text-xs font-semibold text-destructive">
          <AlertOctagon className="h-4 w-4 shrink-0" />
          <span className="truncate">Falhas recentes de CI</span>
        </h2>
        <span className="rounded-md bg-background/70 px-2 py-0.5 font-mono text-[10px] text-destructive">
          {alerts.length} evento(s)
        </span>
      </div>
      <ul className="space-y-2">
        {alerts.map((alert) => {
          const safeHref = safeExternalUrl(alert.htmlUrl);
          return (
            <li
              key={alert.id}
              className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-destructive/15 bg-card/80 px-3 py-2.5 text-xs sm:flex-row sm:items-center sm:justify-between"
            >
              <div className="min-w-0 flex-1">
                <div className="break-words font-medium text-foreground">
                  {alert.workflowName || "Workflow de CI"}
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[10px] text-muted-foreground">
                  <span className="uppercase text-destructive">{alert.conclusion || "failure"}</span>
                  {alert.prNumber ? <span>PR #{alert.prNumber}</span> : null}
                  <span>{formatDateTime(alert.observedAt)}</span>
                </div>
              </div>
              {safeHref ? (
                <a
                  href={safeHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex shrink-0 items-center gap-1 text-[11px] font-medium text-primary hover:underline"
                >
                  Ver log
                  <ExternalLink className="h-3 w-3" />
                </a>
              ) : null}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
