import { describe, expect, it } from "vitest";
import type { Task, TaskStatus } from "@/lib/demo-types";
import { compareIssueNumbers, filterAndSortTasks, parseIssueNumber } from "@/lib/task-sorting";

function makeTask(overrides: Partial<Task> & { id: string; externalKey: string }): Task {
  return {
    projectId: "proj-1",
    titleSanitized: `Tarefa ${overrides.externalKey}`,
    status: "TODO",
    progress: 0,
    optimistic: 1,
    mostLikely: 2,
    pessimistic: 4,
    totalFloat: 0,
    criticalityIndex: 0,
    risks: [],
    ...overrides,
  };
}

describe("parseIssueNumber & compareIssueNumbers (BDD-01)", () => {
  it("extrai o número inteiro de externalKey e retorna Infinity quando não há dígitos", () => {
    expect(parseIssueNumber("#1")).toBe(1);
    expect(parseIssueNumber("#17")).toBe(17);
    expect(parseIssueNumber("ISSUE-42")).toBe(42);
    expect(parseIssueNumber("SEM-NUM-A")).toBe(Number.POSITIVE_INFINITY);
  });

  it("ordena numericamente #1, #2, #10, #17 mantendo não-numerados sempre ao final em asc e desc", () => {
    const noNumA = makeTask({ id: "t-na", externalKey: "SEM-NUM-A" });
    const noNumB = makeTask({ id: "t-nb", externalKey: "SEM-NUM-B" });
    const tasks: Task[] = [
      makeTask({ id: "t-1", externalKey: "#1" }),
      makeTask({ id: "t-10", externalKey: "#10" }),
      noNumA,
      makeTask({ id: "t-2", externalKey: "#2" }),
      noNumB,
      makeTask({ id: "t-17", externalKey: "#17" }),
    ];

    const ascKeys = filterAndSortTasks(tasks, {
      statusFilter: "ALL",
      sortBy: "issue",
      sortDir: "asc",
    }).map((t) => t.externalKey);
    expect(ascKeys).toEqual(["#1", "#2", "#10", "#17", "SEM-NUM-A", "SEM-NUM-B"]);

    const descKeys = filterAndSortTasks(tasks, {
      statusFilter: "ALL",
      sortBy: "issue",
      sortDir: "desc",
    }).map((t) => t.externalKey);
    expect(descKeys).toEqual(["#17", "#10", "#2", "#1", "SEM-NUM-A", "SEM-NUM-B"]);

    expect(Number.isNaN(compareIssueNumbers(noNumA, noNumB, "asc"))).toBe(false);
    expect(Number.isNaN(compareIssueNumbers(noNumA, noNumB, "desc"))).toBe(false);
  });
});

describe("filterAndSortTasks por progresso, criticidade, status e filtro (BDD-02..04)", () => {
  it("ordena por progresso c_i decrescente com desempate determinístico pelo número da issue (BDD-02)", () => {
    const tasks: Task[] = [
      makeTask({ id: "t-a", externalKey: "#10", progress: 0.25 }),
      makeTask({ id: "t-b", externalKey: "#5", progress: 0.0 }),
      makeTask({ id: "t-c", externalKey: "#8", progress: 0.8 }),
      makeTask({ id: "t-d", externalKey: "#2", progress: 0.25 }),
    ];

    const sorted = filterAndSortTasks(tasks, {
      statusFilter: "ALL",
      sortBy: "progress",
      sortDir: "desc",
    });
    expect(sorted.map((t) => t.externalKey)).toEqual(["#8", "#2", "#10", "#5"]);
  });

  it("ordena por índice de criticidade (IC_i) desc e por status asc (BDD-03)", () => {
    const statuses: TaskStatus[] = ["CANCELLED", "TODO", "DONE", "IN_PROGRESS", "IN_REVIEW"];
    const tasks: Task[] = statuses.map((status, idx) =>
      makeTask({
        id: `t-${idx}`,
        externalKey: `#${idx + 1}`,
        status,
        criticalityIndex: [15, 85, 5, 60, 95][idx] ?? 0,
      }),
    );

    const byCriticality = filterAndSortTasks(tasks, {
      statusFilter: "ALL",
      sortBy: "criticality",
      sortDir: "desc",
    });
    expect(byCriticality.map((t) => t.criticalityIndex)).toEqual([95, 85, 60, 15, 5]);

    const byStatus = filterAndSortTasks(tasks, {
      statusFilter: "ALL",
      sortBy: "status",
      sortDir: "asc",
    });
    expect(byStatus.map((t) => t.status)).toEqual([
      "IN_REVIEW",
      "IN_PROGRESS",
      "TODO",
      "DONE",
      "CANCELLED",
    ]);
  });

  it("filtra por status combinado com ordenação sem mutar o array original (BDD-04)", () => {
    const original: Task[] = [
      makeTask({ id: "t-1", externalKey: "#12", status: "IN_PROGRESS", progress: 0.5 }),
      makeTask({ id: "t-2", externalKey: "#3", status: "TODO", progress: 0 }),
      makeTask({ id: "t-3", externalKey: "#4", status: "IN_PROGRESS", progress: 0.25 }),
      makeTask({ id: "t-4", externalKey: "#9", status: "DONE", progress: 1 }),
    ];
    const snapshot = original.map((t) => t.id);

    const filtered = filterAndSortTasks(original, {
      statusFilter: "IN_PROGRESS",
      sortBy: "issue",
      sortDir: "asc",
    });
    expect(filtered.map((t) => t.externalKey)).toEqual(["#4", "#12"]);
    expect(filtered.every((t) => t.status === "IN_PROGRESS")).toBe(true);
    expect(original.map((t) => t.id)).toEqual(snapshot);
  });
});
