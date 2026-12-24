import { cn } from "@/lib/utils";

export function LogoMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 36 36" fill="none" className={cn("h-9 w-9", className)} aria-hidden="true">
      <rect x="1" y="1" width="34" height="34" rx="10" fill="var(--primary)" />
      <path d="M10 24.5V12l8-4 8 4v12l-8 4-8-4Z" stroke="var(--primary-foreground)" strokeWidth="1.7" strokeLinejoin="round" />
      <path d="m10 12 8 4 8-4M18 16v12" stroke="var(--primary-foreground)" strokeWidth="1.7" strokeLinejoin="round" />
      <circle cx="18" cy="16" r="2.2" fill="var(--primary-foreground)" />
    </svg>
  );
}

export function Logo({ compact = false }: { compact?: boolean }) {
  return (
    <div className="flex items-center gap-3">
      <LogoMark className="h-9 w-9 shrink-0" />
      {!compact && (
        <div className="min-w-0">
          <div className="text-[17px] font-bold leading-none tracking-[-0.04em] text-foreground">tática</div>
          <div className="mt-1.5 text-[8px] font-semibold uppercase tracking-[0.19em] text-muted-foreground">Governed digital twin</div>
        </div>
      )}
    </div>
  );
}
