import type { Task, TaskStatus } from "@/lib/demo-types";

export type TaskSortField = "issue" | "progress" | "criticality" | "status";
export type TaskSortDir = "asc" | "desc";
export type TaskStatusFilter = "ALL" | TaskStatus;

export interface TaskSortOptions {
  statusFilter: TaskStatusFilter;
  sortBy: TaskSortField;
  sortDir: TaskSortDir;
}

export const STATUS_SORT_ORDER: Record<TaskStatus, number> = {
  IN_REVIEW: 0,
  IN_PROGRESS: 1,
  TODO: 2,
  DONE: 3,
  CANCELLED: 4,
};

const ISSUE_NUMBER_RE = /(\d+)/;

export function parseIssueNumber(externalKey: string): number {
  const match = ISSUE_NUMBER_RE.exec(externalKey);
  if (!match?.[1]) return Number.POSITIVE_INFINITY;
  const parsed = Number.parseInt(match[1], 10);
  return Number.isFinite(parsed) ? parsed : Number.POSITIVE_INFINITY;
}

export function compareIssueNumbers(a: Task, b: Task, dir: TaskSortDir): number {
  const na = parseIssueNumber(a.externalKey);
  const nb = parseIssueNumber(b.externalKey);
  const aFinite = Number.isFinite(na);
  const bFinite = Number.isFinite(nb);

  if (!aFinite && !bFinite) {
    const keyDiff = a.externalKey.localeCompare(b.externalKey);
    return keyDiff !== 0 ? keyDiff : a.id.localeCompare(b.id);
  }
  if (!aFinite) return 1;
  if (!bFinite) return -1;

  if (na !== nb) {
    return dir === "asc" ? na - nb : nb - na;
  }
  const keyDiff = a.externalKey.localeCompare(b.externalKey);
  return keyDiff !== 0 ? keyDiff : a.id.localeCompare(b.id);
}

function compareNumericField(aVal: number, bVal: number, dir: TaskSortDir): number {
  if (aVal === bVal) return 0;
  return dir === "asc" ? aVal - bVal : bVal - aVal;
}

function compareByField(a: Task, b: Task, sortBy: TaskSortField, sortDir: TaskSortDir): number {
  switch (sortBy) {
    case "issue":
      return compareIssueNumbers(a, b, sortDir);
    case "progress":
      return compareNumericField(a.progress, b.progress, sortDir);
    case "criticality":
      return compareNumericField(a.criticalityIndex, b.criticalityIndex, sortDir);
    case "status":
      return compareNumericField(STATUS_SORT_ORDER[a.status], STATUS_SORT_ORDER[b.status], sortDir);
  }
}

export function filterAndSortTasks(tasks: readonly Task[], options: TaskSortOptions): Task[] {
  const filtered =
    options.statusFilter === "ALL"
      ? [...tasks]
      : tasks.filter((task) => task.status === options.statusFilter);

  return filtered.sort((a, b) => {
    const primary = compareByField(a, b, options.sortBy, options.sortDir);
    if (primary !== 0) return primary;
    const byIssue = compareIssueNumbers(a, b, "asc");
    if (byIssue !== 0) return byIssue;
    return a.id.localeCompare(b.id);
  });
}
