import { useId } from "react";
import type { Scenario } from "@/lib/demo-types";
import { formatNumber } from "@/lib/format";

export function DistributionChart({ scenario, targetDays }: { scenario: Scenario; targetDays: number }) {
  const id = useId().replaceAll(":", "");
  const width = 760;
  const height = 250;
  const left = 42;
  const right = 18;
  const top = 18;
  const bottom = 38;
  const plotWidth = width - left - right;
  const plotHeight = height - top - bottom;
  const minValue = Math.max(0, Math.floor(Math.min(scenario.tCpm, targetDays, scenario.p50) - 1));
  const maxValue = Math.ceil(Math.max(scenario.p95, targetDays, scenario.p85) + 0.8);
  const maxCount = Math.max(...scenario.distribution, 1);
  const total = scenario.distribution.reduce((sum, value) => sum + value, 0);
  const x = (value: number) => left + ((value - minValue) / (maxValue - minValue)) * plotWidth;
  const step = plotWidth / scenario.distribution.length;
  const barWidth = Math.max(3, step * 0.72);
  let cumulative = 0;
  const cdfPoints = scenario.distribution.map((count, index) => {
    cumulative += count;
    const value = minValue + ((index + 1) / scenario.distribution.length) * (maxValue - minValue);
    return `${x(value)},${top + plotHeight - (cumulative / total) * plotHeight}`;
  });
  const cdfPath = `M ${left},${top + plotHeight} L ${cdfPoints.join(" L ")}`;
  const areaPath = `${cdfPath} L ${left + plotWidth},${top + plotHeight} Z`;
  const ticks = Array.from({ length: 5 }, (_, index) => minValue + ((maxValue - minValue) / 4) * index);
  const references = [
    { value: scenario.tCpm, label: "T CPM", color: "var(--muted-foreground)", dash: "3 4" },
    { value: targetDays, label: "Meta", color: "var(--chart-4)", dash: "5 4" },
    { value: scenario.p85, label: "P85", color: "var(--primary)", dash: undefined },
  ];

  return (
    <div className="min-w-0 max-w-full">
      <div className="scrollbar-subtle max-w-full overflow-x-auto pb-1">
        <svg viewBox={`0 0 ${width} ${height}`} className="h-auto w-full min-w-[560px]" role="img" aria-labelledby={`${id}-title ${id}-desc`}>
          <title id={`${id}-title`}>Distribuição probabilística do término do projeto</title>
          <desc id={`${id}-desc`}>Histograma de duração com curva de distribuição acumulada e referências CPM, meta e P85.</desc>
          <defs>
            <linearGradient id={`${id}-bars`} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="var(--chart-1)" stopOpacity="0.85" />
              <stop offset="100%" stopColor="var(--chart-1)" stopOpacity="0.2" />
            </linearGradient>
          </defs>
          {[0, 0.25, 0.5, 0.75, 1].map((fraction) => (
            <line key={fraction} x1={left} x2={left + plotWidth} y1={top + fraction * plotHeight} y2={top + fraction * plotHeight} stroke="var(--border)" strokeWidth="1" strokeDasharray="2 5" />
          ))}
          {scenario.distribution.map((count, index) => {
            const barHeight = (count / maxCount) * plotHeight * 0.9;
            return <rect key={`${count}-${index}`} x={left + index * step + (step - barWidth) / 2} y={top + plotHeight - barHeight} width={barWidth} height={barHeight} rx="2" fill={`url(#${id}-bars)`} />;
          })}
          <path d={areaPath} fill="var(--chart-2)" opacity="0.06" />
          <path d={cdfPath} fill="none" stroke="var(--chart-2)" strokeWidth="2.2" strokeLinejoin="round" strokeLinecap="round" />
          {references.map((reference) => (
            <g key={reference.label}>
              <line x1={x(reference.value)} x2={x(reference.value)} y1={top} y2={top + plotHeight} stroke={reference.color} strokeWidth={reference.label === "P85" ? 2 : 1.4} strokeDasharray={reference.dash} />
              <text x={x(reference.value)} y={top - 5} textAnchor="middle" fill={reference.color} fontSize="9" fontFamily="var(--font-mono)" fontWeight="600">{reference.label}</text>
            </g>
          ))}
          {ticks.map((tick) => (
            <text key={tick} x={x(tick)} y={height - 13} textAnchor="middle" fill="var(--muted-foreground)" fontSize="10" fontFamily="var(--font-mono)">{formatNumber(tick, 1)}</text>
          ))}
          <text x={left + plotWidth} y={height - 1} textAnchor="end" fill="var(--muted-foreground)" fontSize="9">dias úteis</text>
        </svg>
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-x-5 gap-y-2 border-t pt-3 text-[11px] text-muted-foreground">
        <span className="flex items-center gap-2"><span className="h-2 w-3 rounded-sm bg-chart-1/60" /> Frequência simulada</span>
        <span className="flex items-center gap-2"><span className="h-0.5 w-4 bg-chart-2" /> CDF acumulada</span>
        <span className="ml-auto font-mono text-[10px]">100.000 iterações · semente 420042</span>
      </div>
    </div>
  );
}
