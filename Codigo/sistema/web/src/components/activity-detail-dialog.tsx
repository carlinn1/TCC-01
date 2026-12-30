import { useEffect, useState, type ReactNode } from "react";
import { CheckSquare, ExternalLink, FileCode2, GitCommit, GitPullRequest, MessageSquare, PlayCircle, Square, Tag } from "lucide-react";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { apiRequest } from "@/lib/api-client";
import { safeExternalUrl } from "@/lib/security-headers";

export interface ActivityDetailTarget {
  type: "ISSUE" | "PR" | "COMMIT" | "CI";
  ref: string;
  title?: string;
}

interface DetailComment {
  author: string;
  body: string;
  created_at: string;
}

interface DetailFile {
  filename: string;
  status: string;
  additions: number;
  deletions: number;
  patch?: string;
  truncated?: boolean;
}

interface DetailJob {
  name: string;
  status: string;
  conclusion: string;
}

interface ActivityDetail {
  type: string;
  id: string;
  title: string;
  state: string;
  author_login: string;
  body?: string;
  html_url?: string;
  created_at?: string;
  labels?: string[];
  merged_by?: string;
  comments?: DetailComment[];
  files?: DetailFile[];
  jobs?: DetailJob[];
}

function DetailIcon({ type }: { type: string }) {
  if (type === "PR") return <GitPullRequest className="h-4 w-4 text-primary" />;
  if (type === "COMMIT") return <GitCommit className="h-4 w-4 text-success" />;
  if (type === "CI") return <PlayCircle className="h-4 w-4 text-warning" />;
  return <Tag className="h-4 w-4 text-muted-foreground" />;
}

/**
 * Renders inline **bold** and `code` segments safely as React elements (zero dangerouslySetInnerHTML).
 */
function renderInline(text: string): ReactNode[] {
  const parts = text.split(/(\*\*[^*]+\*\*|`[^`]+`)/g);
  return parts.map((part, i) => {
    if (part.startsWith("**") && part.endsWith("**") && part.length > 4) {
      return <strong key={i} className="font-semibold text-foreground">{part.slice(2, -2)}</strong>;
    }
    if (part.startsWith("`") && part.endsWith("`") && part.length > 2) {
      return <code key={i} className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground break-words [overflow-wrap:anywhere]">{part.slice(1, -1)}</code>;
    }
    return <span key={i} className="break-words [overflow-wrap:anywhere]">{part}</span>;
  });
}

/**
 * Pure-React safe Markdown renderer supporting headings, checklists, lists, rules, and fenced code blocks.
 */
function SafeMarkdown({ content }: { content: string }) {
  const lines = content.split("\n");
  const blocks: ReactNode[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i] ?? "";
    const trimmed = line.trim();

    if (trimmed.startsWith("```")) {
      const lang = trimmed.slice(3).trim();
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !(lines[i] ?? "").trim().startsWith("```")) {
        codeLines.push(lines[i] ?? "");
        i++;
      }
      i++;
      blocks.push(
        <div key={`code-${i}`} className="my-2 max-w-full overflow-hidden rounded-lg border bg-muted/40">
          {lang && <div className="border-b bg-muted/60 px-3 py-1 font-mono text-[10px] uppercase tracking-wider text-muted-foreground">{lang}</div>}
          <pre className="max-w-full overflow-x-auto p-3 font-mono text-[11px] leading-5 text-foreground/90">{codeLines.join("\n")}</pre>
        </div>
      );
      continue;
    }

    if (!trimmed) {
      i++;
      continue;
    }

    if (/^---+$/.test(trimmed)) {
      blocks.push(<hr key={`hr-${i}`} className="my-3 border-border" />);
      i++;
      continue;
    }

    const heading = trimmed.match(/^(#{1,3})\s+(.*)$/);
    if (heading) {
      const level = heading[1]?.length ?? 2;
      const text = heading[2] ?? "";
      const cls = level === 1
        ? "mt-4 mb-1.5 text-base font-semibold tracking-tight text-foreground"
        : level === 2
          ? "mt-4 mb-1.5 border-b pb-1 text-sm font-semibold text-foreground"
          : "mt-3 mb-1 text-xs font-semibold uppercase tracking-wide text-muted-foreground";
      blocks.push(<div key={`h-${i}`} className={cls}>{renderInline(text)}</div>);
      i++;
      continue;
    }

    const check = trimmed.match(/^[-*]\s+\[([ xX])\]\s+(.*)$/);
    if (check) {
      const done = (check[1] ?? "").toLowerCase() === "x";
      blocks.push(
        <div key={`chk-${i}`} className="flex min-w-0 items-start gap-2 pl-1 text-xs leading-relaxed">
          {done ? <CheckSquare className="mt-0.5 h-3.5 w-3.5 shrink-0 text-success" /> : <Square className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
          <span className={done ? "min-w-0 flex-1 break-words [overflow-wrap:anywhere] line-through text-muted-foreground" : "min-w-0 flex-1 break-words [overflow-wrap:anywhere] text-foreground/90"}>{renderInline(check[2] ?? "")}</span>
        </div>
      );
      i++;
      continue;
    }

    const bullet = trimmed.match(/^[-*]\s+(.*)$/);
    if (bullet) {
      blocks.push(
        <div key={`li-${i}`} className="flex min-w-0 items-start gap-2 pl-2 text-xs leading-relaxed text-foreground/90">
          <span className="mt-2 h-1 w-1 shrink-0 rounded-full bg-primary" />
          <span className="min-w-0 flex-1 break-words [overflow-wrap:anywhere]">{renderInline(bullet[1] ?? "")}</span>
        </div>
      );
      i++;
      continue;
    }

    const ordered = trimmed.match(/^(\d+)\.\s+(.*)$/);
    if (ordered) {
      blocks.push(
        <div key={`ol-${i}`} className="flex min-w-0 items-start gap-2 pl-2 text-xs leading-relaxed text-foreground/90">
          <span className="shrink-0 font-mono text-[11px] font-semibold text-primary">{ordered[1]}.</span>
          <span className="min-w-0 flex-1 break-words [overflow-wrap:anywhere]">{renderInline(ordered[2] ?? "")}</span>
        </div>
      );
      i++;
      continue;
    }

    blocks.push(<p key={`p-${i}`} className="min-w-0 text-xs leading-relaxed text-foreground/90 break-words [overflow-wrap:anywhere]">{renderInline(trimmed)}</p>);
    i++;
  }

  return <div className="min-w-0 space-y-1.5 break-words [overflow-wrap:anywhere]">{blocks}</div>;
}

function PatchBlock({ patch, truncated }: { patch: string; truncated?: boolean | undefined }) {
  return (
    <div className="mt-2 max-w-full overflow-x-auto rounded-md border bg-muted/30">
      <pre className="p-2 font-mono text-[11px] leading-5">
        {patch.split("\n").map((line, idx) => {
          const cls = line.startsWith("+")
            ? "bg-success-soft/60 text-success"
            : line.startsWith("-")
              ? "bg-danger-soft/60 text-destructive"
              : "text-foreground/80";
          return (
            <div key={idx} className={`whitespace-pre px-1.5 ${cls}`}>
              {line || " "}
            </div>
          );
        })}
      </pre>
      {truncated && (
        <div className="border-t px-3 py-1 text-[10px] text-muted-foreground">
          Diff truncado para leitura segura (primeiras 400 linhas).
        </div>
      )}
    </div>
  );
}

/**
 * Displays formatted read-only Issue, PR, Commit or CI content inside Tática using pure React elements (zero XSS).
 */
export function ActivityDetailDialog({
  projectId,
  target,
  onClose,
}: {
  projectId: string;
  target: ActivityDetailTarget | null;
  onClose: () => void;
}) {
  const [detail, setDetail] = useState<ActivityDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!target) {
      setDetail(null);
      setError(null);
      return;
    }
    let active = true;
    setLoading(true);
    setError(null);
    setDetail(null);
    const qs = new URLSearchParams({ type: target.type, id: target.ref });
    apiRequest<ActivityDetail>(`/api/v1/projects/${projectId}/activity/detail?${qs.toString()}`)
      .then((res) => { if (active) setDetail(res); })
      .catch((err: unknown) => {
        if (active) setError(err instanceof Error ? err.message : "Não foi possível carregar o conteúdo.");
      })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [projectId, target]);

  return (
    <Dialog open={target !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden rounded-2xl p-4 sm:w-full sm:max-w-3xl sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 border-b pb-4 pr-12 text-left">
          <DialogTitle className="flex min-w-0 items-start gap-2.5 text-base font-semibold leading-snug sm:text-lg">
            <span className="mt-0.5 grid h-8 w-8 shrink-0 place-items-center rounded-lg border bg-muted/40">
              <DetailIcon type={target?.type ?? "ISSUE"} />
            </span>
            <span className="min-w-0 flex-1 break-words [overflow-wrap:anywhere]">{detail?.title || target?.title || "Carregando…"}</span>
          </DialogTitle>
          <DialogDescription className="flex flex-wrap items-center gap-x-3 gap-y-1.5 pt-1 text-xs">
            {detail?.state && (
              <span className="rounded-full bg-secondary px-2 py-0.5 font-mono text-[10px] font-semibold uppercase tracking-wide text-foreground">
                {detail.state}
              </span>
            )}
            {detail?.author_login && <span className="font-mono text-foreground/80 break-all">@{detail.author_login}</span>}
            {detail?.merged_by && <span className="font-mono break-all">merge por @{detail.merged_by}</span>}
            {detail?.created_at && <span>{new Date(detail.created_at).toLocaleString("pt-BR")}</span>}
            {(() => {
              const safeUrl = safeExternalUrl(detail?.html_url);
              return safeUrl ? (
                <a href={safeUrl} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-medium text-primary hover:underline">
                  Abrir no GitHub <ExternalLink className="h-3 w-3" />
                </a>
              ) : null;
            })()}
          </DialogDescription>
        </DialogHeader>
        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto overflow-x-hidden pr-0.5">

        {loading && <div className="py-12 text-center text-xs text-muted-foreground">Carregando conteúdo do repositório…</div>}
        {error && <div className="rounded-lg border border-destructive/30 bg-danger-soft p-4 text-xs text-destructive">{error}</div>}

        {detail && (
          <div className="space-y-5 pt-1">
            {detail.labels && detail.labels.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {detail.labels.map((lb) => (
                  <span key={lb} className="rounded-full border border-primary/20 bg-accent px-2.5 py-0.5 text-[10px] font-medium text-accent-foreground">
                    {lb}
                  </span>
                ))}
              </div>
            )}

            {detail.body && (
              <div className="rounded-xl border bg-card p-4 sm:p-5">
                <SafeMarkdown content={detail.body} />
              </div>
            )}

            {detail.comments && detail.comments.length > 0 && (
              <div className="space-y-2.5">
                <div className="flex items-center gap-1.5 text-xs font-semibold">
                  <MessageSquare className="h-3.5 w-3.5 text-primary" />
                  Comentários ({detail.comments.length})
                </div>
                {detail.comments.map((cm, idx) => (
                  <div key={idx} className="rounded-xl border bg-muted/20 p-4 text-xs">
                    <div className="mb-2 flex items-center gap-2 border-b pb-1.5 text-[10px] text-muted-foreground">
                      <span className="font-mono font-semibold text-foreground">@{cm.author}</span>
                      <span>{new Date(cm.created_at).toLocaleString("pt-BR")}</span>
                    </div>
                    <SafeMarkdown content={cm.body} />
                  </div>
                ))}
              </div>
            )}

            {detail.files && detail.files.length > 0 && (
              <div className="space-y-3">
                <div className="flex items-center gap-1.5 text-xs font-semibold">
                  <FileCode2 className="h-3.5 w-3.5 text-primary" />
                  Arquivos alterados ({detail.files.length})
                </div>
                {detail.files.map((f) => (
                  <div key={f.filename} className="min-w-0 rounded-xl border p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                      <span className="min-w-0 break-all font-mono font-medium">{f.filename}</span>
                      <span className="shrink-0 font-mono text-[10px]">
                        <span className="text-success">+{f.additions}</span>{" "}
                        <span className="text-destructive">-{f.deletions}</span>
                      </span>
                    </div>
                    {f.patch && <PatchBlock patch={f.patch} truncated={f.truncated} />}
                  </div>
                ))}
              </div>
            )}

            {detail.jobs && detail.jobs.length > 0 && (
              <div className="space-y-2">
                <div className="flex items-center gap-1.5 text-xs font-semibold">
                  <PlayCircle className="h-3.5 w-3.5 text-warning" />
                  Jobs ({detail.jobs.length})
                </div>
                {detail.jobs.map((job, idx) => (
                  <div key={idx} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs">
                    <span className="min-w-0 break-words font-medium">{job.name}</span>
                    <span className="shrink-0 rounded bg-secondary px-2 py-0.5 font-mono text-[10px]">{job.conclusion || job.status}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
