import { History } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import type { SimulationHistoryItem } from "@/lib/demo-types";
import { formatDateTime, formatNumber } from "@/lib/format";

/**
 * Exibe o histórico real de simulações persistidas no PostgreSQL 16 (tabela no desktop, cards no mobile).
 */
export function SimulationHistory({
  items,
  targetDays,
  currentStateVersion,
}: {
  items: SimulationHistoryItem[];
  targetDays: number;
  currentStateVersion: number;
}) {
  if (items.length === 0) return null;
  const ordered = [...items].sort((a, b) => (Date.parse(b.createdAt) || 0) - (Date.parse(a.createdAt) || 0));
  const isItemStale = (item: SimulationHistoryItem) => item.isStale || item.baseStateVersion < currentStateVersion;

  return (
    <section className="mb-6 overflow-hidden rounded-xl border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b p-5">
        <div className="min-w-0">
          <h2 className="flex items-center gap-2 text-sm font-semibold">
            <History className="h-4 w-4 text-primary" />
            Histórico de simulações
          </h2>
          <p className="mt-1 text-[11px] text-muted-foreground">
            Execuções persistidas (BASELINE não-parcial) · ordenadas da mais recente para a mais antiga
          </p>
        </div>
        <span className="rounded-md bg-secondary px-2 py-1 font-mono text-[10px] text-muted-foreground">
          {ordered.length} registro(s)
        </span>
      </div>

      <div className="hidden overflow-x-auto md:block">
        <table className="w-full min-w-[760px] border-collapse text-left">
          <thead className="bg-secondary/50 text-[10px] uppercase tracking-wider text-muted-foreground">
            <tr>
              <th className="px-4 py-2.5 font-medium">Execução</th>
              <th className="px-4 py-2.5 font-medium">Versão</th>
              <th className="px-4 py-2.5 font-medium">Parâmetros</th>
              <th className="px-4 py-2.5 font-medium">T CPM</th>
              <th className="px-4 py-2.5 font-medium">P50 / P85 / P95</th>
              <th className="px-4 py-2.5 font-medium">P(F ≤ meta)</th>
              <th className="px-4 py-2.5 font-medium">Estado</th>
            </tr>
          </thead>
          <tbody className="divide-y text-xs">
            {ordered.map((item) => {
              const stale = isItemStale(item);
              return (
                <tr key={item.id}>
                  <td className="px-4 py-3 font-mono text-[11px] text-muted-foreground">{formatDateTime(item.createdAt)}</td>
                  <td className="px-4 py-3 font-mono">v{item.baseStateVersion}</td>
                  <td className="px-4 py-3 font-mono text-[11px] text-muted-foreground">
                    {item.iterations.toLocaleString("pt-BR")} · seed {item.seed}
                    {item.correlationRho > 0 ? ` · ρ=${formatNumber(item.correlationRho, 2)}` : ""}
                  </td>
                  <td className="px-4 py-3 font-mono">{formatNumber(item.tCpm)}</td>
                  <td className="px-4 py-3 font-mono">
                    {formatNumber(item.p50)} / <strong className={item.p85 > targetDays ? "text-destructive" : "text-foreground"}>{formatNumber(item.p85)}</strong> / {formatNumber(item.p95)}
                  </td>
                  <td className="px-4 py-3 font-mono">{formatNumber(item.probTarget * 100, 1)}%</td>
                  <td className="px-4 py-3">
                    <Badge variant="outline" className={stale ? "border-warning/30 bg-warning-soft text-[10px] text-warning" : "border-success/30 bg-success-soft text-[10px] text-success"}>
                      {stale ? "Stale" : "Atual"}
                    </Badge>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      <div className="divide-y md:hidden">
        {ordered.map((item) => {
          const stale = isItemStale(item);
          return (
            <div key={item.id} className="space-y-2 p-4 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="font-mono text-[11px] text-muted-foreground">{formatDateTime(item.createdAt)} · v{item.baseStateVersion}</span>
                <Badge variant="outline" className={stale ? "border-warning/30 bg-warning-soft text-[10px] text-warning" : "border-success/30 bg-success-soft text-[10px] text-success"}>
                  {stale ? "Stale" : "Atual"}
                </Badge>
              </div>
              <div className="grid grid-cols-2 gap-2 font-mono text-[11px]">
                <div>P50/P85/P95: {formatNumber(item.p50)}/{formatNumber(item.p85)}/{formatNumber(item.p95)}</div>
                <div className="text-right">P(F≤meta): {formatNumber(item.probTarget * 100, 1)}%</div>
              </div>
              <div className="font-mono text-[10px] text-muted-foreground">
                {item.iterations.toLocaleString("pt-BR")} iter. · seed {item.seed}
                {item.correlationRho > 0 ? ` · ρ=${formatNumber(item.correlationRho, 2)}` : ""}
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
