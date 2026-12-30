import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api-client";

const mockApiRequest = vi.fn();
const mockStartOAuth = vi.fn();
let mockRole: "MANAGER" | "DEVELOPER" | "AUDITOR" = "MANAGER";

vi.mock("@tanstack/react-router", () => ({
  createFileRoute: () => (opts: { component: React.ComponentType }) => ({
    options: opts,
    useParams: () => ({ projectId: "p1" }),
  }),
  Link: ({ children, ...rest }: { children: React.ReactNode }) => <a {...rest}>{children}</a>,
}));

vi.mock("@/lib/api-client", async (orig) => {
  const actual = await orig<typeof import("@/lib/api-client")>();
  return {
    ...actual,
    isMockMode: false,
    apiRequest: (...args: unknown[]) => mockApiRequest(...args),
  };
});

vi.mock("@/lib/demo-store", () => ({
  useDemo: () => ({
    state: {
      projects: [{ id: "p1", name: "TCC", userRole: mockRole, scenario: { isStale: false } }],
      tasks: [{ id: "t10", projectId: "p1", externalKey: "#10", progress: 0.5, optimistic: 1, mostLikely: 2, pessimistic: 4, criticalityIndex: 0.72 }],
    },
    startOAuth: mockStartOAuth,
  }),
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}));

import { Route, extractBoardsReturnToPath } from "@/routes/projects/$projectId/boards";

const sampleResponse = {
  name_with_owner: "carlinn1/tcc",
  token_mode: "personal",
  needs_project_scope: false,
  fallback_needs_project_scope: false,
  boards: [
    {
      id: "PVT_1",
      number: 1,
      title: "Sprint 01",
      url: "https://github.com/users/carlinn1/projects/1",
      closed: false,
      status_field_id: "PVTSSF_1",
      status_field_name: "Status",
      columns: [
        { id: "opt_todo", name: "Todo", color: "GREEN" },
        { id: "opt_doing", name: "In Progress", color: "YELLOW" },
      ],
      has_next_items: false,
      items: [
        {
          id: "PVTI_1",
          type: "ISSUE",
          content_type: "Issue",
          content_number: 10,
          title: "Implementar Kanban",
          html_url: "https://github.com/carlinn1/tcc/issues/10",
          status_option_id: "opt_todo",
          has_task: true,
          task_id: "t10",
          progress: 0.5,
          t_o: 1,
          t_m: 2,
          t_p: 4,
        },
        {
          id: "PVTI_2",
          type: "DRAFT_ISSUE",
          content_type: "DraftIssue",
          title: "Rascunho malicioso",
          body: "<img src=x onerror=alert(1)>",
          html_url: "javascript:alert(1)",
          status_option_id: "opt_todo",
        },
      ],
    },
  ],
};

describe("BoardsPage (GitHub Projects v2)", () => {
  const Page = Route.options.component as React.ComponentType;

  beforeEach(() => {
    mockApiRequest.mockReset();
    mockStartOAuth.mockReset();
    window.sessionStorage.clear();
    Element.prototype.scrollIntoView = vi.fn();
    Element.prototype.hasPointerCapture = vi.fn(() => false);
    Element.prototype.releasePointerCapture = vi.fn();
  });

  it("renders read-only mode for AUDITOR with no write controls and no reconnect CTA", async () => {
    mockRole = "AUDITOR";
    mockApiRequest.mockResolvedValue({ ...sampleResponse, token_mode: "integration_readonly", needs_project_scope: true, fallback_needs_project_scope: true });
    render(<Page />);

    await screen.findByText("Implementar Kanban");
    expect(screen.getByText("Somente leitura")).toBeInTheDocument();
    expect(screen.getByText("c_i 50%")).toBeInTheDocument();
    expect(screen.getByText("IC 72%")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Criar quadro no GitHub/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Adicionar item/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Reconectar GitHub/i })).not.toBeInTheDocument();
    expect(screen.getByText(/gestor deste projeto precisa reconectar o GitHub/i)).toBeInTheDocument();
  });

  it("renders XSS-safe DraftIssue body as plain text, strips javascript: links, and filters cards", async () => {
    mockRole = "DEVELOPER";
    mockApiRequest.mockResolvedValue(sampleResponse);
    render(<Page />);

    await screen.findByText("Rascunho malicioso");
    expect(screen.getByText("<img src=x onerror=alert(1)>")).toBeInTheDocument();
    expect(document.querySelector('a[href^="javascript:"]')).toBeNull();
    const validLink = screen.getByRole("link", { name: /Abrir Implementar Kanban no GitHub/i });
    expect(validLink).toHaveAttribute("rel", "noopener noreferrer");

    fireEvent.click(screen.getByRole("button", { name: "Rascunhos" }));
    expect(screen.queryByText("Implementar Kanban")).not.toBeInTheDocument();
    expect(screen.getByText("Rascunho malicioso")).toBeInTheDocument();
  });

  it("shows reconnect banner for MANAGER when needs_project_scope is true", async () => {
    mockRole = "MANAGER";
    mockApiRequest.mockResolvedValue({ ...sampleResponse, needs_project_scope: true });
    render(<Page />);

    const btn = await screen.findByRole("button", { name: /Reconectar GitHub com permissão de Projects/i });
    fireEvent.click(btn);
    expect(window.sessionStorage.getItem("tatica.oauth_return_to")).toBe("/projects/p1/boards");
    expect(mockStartOAuth).toHaveBeenCalledWith("github", "connect");
  });

  it("immediately shows created board without clicking Refresh", async () => {
    mockRole = "MANAGER";
    mockApiRequest
      .mockResolvedValueOnce({ ...sampleResponse, boards: [] })
      .mockResolvedValueOnce({ id: "PVT_new99", number: 9, title: "Sprint Instant", url: "https://github.com/users/carlinn1/projects/9", columns: [] })
      .mockResolvedValueOnce({ ...sampleResponse, boards: [{ id: "PVT_new99", number: 9, title: "Sprint Instant", url: "https://github.com/users/carlinn1/projects/9", closed: false, columns: [], items: [], has_next_items: false }] });
    render(<Page />);

    const openBtn = await screen.findAllByRole("button", { name: /Criar quadro no GitHub/i });
    fireEvent.click(openBtn[0]!);
    fireEvent.change(screen.getByLabelText("Título do quadro"), { target: { value: "Sprint Instant" } });
    fireEvent.click(screen.getByRole("button", { name: /Criar e vincular/i }));

    await waitFor(() => {
      expect(screen.getByText(/#9 · Sprint Instant/i)).toBeInTheDocument();
    });
  });

  it("pre-selects clicked column and shows newly added item immediately", async () => {
    mockRole = "DEVELOPER";
    mockApiRequest
      .mockResolvedValueOnce(sampleResponse)
      .mockResolvedValueOnce({
        item_id: "PVTI_new",
        board_id: "PVT_1",
        initial_column_applied: true,
        item: {
          id: "PVTI_new",
          type: "DRAFT",
          content_type: "DraftIssue",
          title: "Cartão imediato",
          status_option_id: "opt_doing",
          status_name: "In Progress",
        },
      })
      .mockResolvedValueOnce(sampleResponse);
    render(<Page />);

    await screen.findByText("Implementar Kanban");
    const doingCol = screen.getByRole("region", { name: "Coluna In Progress" });
    fireEvent.click(within(doingCol).getByRole("button", { name: /Adicionar item/i }));
    fireEvent.change(screen.getByLabelText("Título"), { target: { value: "Cartão imediato" } });
    fireEvent.click(screen.getByRole("button", { name: /^Adicionar$/i }));

    await waitFor(() => {
      expect(within(screen.getByRole("region", { name: "Coluna In Progress" })).getByText("Cartão imediato")).toBeInTheDocument();
    });
    expect(mockApiRequest).toHaveBeenCalledWith(
      "/api/v1/projects/p1/github/boards/PVT_1/items",
      expect.objectContaining({
        method: "POST",
        body: expect.stringContaining(`"status_option_id":"opt_doing"`),
      }),
    );
  });

  it("rolls back optimistic column move via Radix Select when PATCH fails", async () => {
    mockRole = "DEVELOPER";
    mockApiRequest.mockResolvedValueOnce(sampleResponse);
    mockApiRequest.mockRejectedValueOnce(new ApiError(502, "github down", undefined, "ERROR", { error: "github down" }));
    render(<Page />);

    const trigger = await screen.findByLabelText("Mover Implementar Kanban para coluna");
    fireEvent.click(trigger);
    const doingOption = await screen.findByRole("option", { name: "In Progress" });
    fireEvent.click(doingOption);

    await waitFor(() => {
      expect(mockApiRequest).toHaveBeenCalledWith(
        "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_1/status",
        expect.objectContaining({ method: "PATCH" }),
      );
    });
    await waitFor(() => {
      expect(screen.getByLabelText("Mover Implementar Kanban para coluna")).toHaveTextContent("Todo");
    });
  });

  it("opens card detail modal to calibrate PERT inline, edit title-only without wiping body, and convert DraftIssue", async () => {
    mockRole = "DEVELOPER";
    mockApiRequest
      .mockResolvedValueOnce(sampleResponse)
      .mockResolvedValueOnce({ title: "Implementar Kanban v2" })
      .mockResolvedValueOnce(sampleResponse)
      .mockResolvedValueOnce({ t_o: 2, t_m: 3, t_p: 5 })
      .mockResolvedValueOnce(sampleResponse)
      .mockResolvedValueOnce({
        converted: true,
        issue_number: 55,
        item: { id: "PVTI_2", type: "ISSUE", content_type: "Issue", content_number: 55, title: "Rascunho malicioso", status_option_id: "opt_todo", has_task: true, task_id: "t55", needs_estimate: true },
      })
      .mockResolvedValueOnce(sampleResponse);
    render(<Page />);

    const cardBtn = await screen.findByRole("button", { name: /Abrir cartão Implementar Kanban/i });
    fireEvent.click(cardBtn);
    fireEvent.change(screen.getByLabelText("Título"), { target: { value: "Implementar Kanban v2" } });
    fireEvent.click(screen.getByRole("button", { name: /Salvar alterações/i }));
    await waitFor(() => {
      expect(mockApiRequest).toHaveBeenCalledWith(
        "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_1",
        expect.objectContaining({ method: "PATCH", body: JSON.stringify({ title: "Implementar Kanban v2" }) }),
      );
    });
    expect(screen.getByText(/Métricas & Calibração PERT/i)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Otimista (t_o)"), { target: { value: "2" } });
    fireEvent.change(screen.getByLabelText("Provável (t_m)"), { target: { value: "3" } });
    fireEvent.change(screen.getByLabelText("Pessimista (t_p)"), { target: { value: "5" } });
    fireEvent.click(screen.getByRole("button", { name: /Salvar PERT/i }));
    await waitFor(() => {
      expect(mockApiRequest).toHaveBeenCalledWith(
        "/api/v1/projects/p1/tasks/t10/estimate",
        expect.objectContaining({ method: "PATCH", body: JSON.stringify({ t_o: 2, t_m: 3, t_p: 5 }) }),
      );
    });
    fireEvent.keyDown(document.body, { key: "Escape" });

    const draftBtn = await screen.findByRole("button", { name: /Abrir cartão Rascunho malicioso/i });
    fireEvent.click(draftBtn);
    expect(screen.getByText(/Rascunhos ainda não entram no cálculo de prazo/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Converter em Issue do repositório/i }));
    await waitFor(() => {
      expect(mockApiRequest).toHaveBeenCalledWith(
        "/api/v1/projects/p1/github/boards/PVT_1/items/PVTI_2/convert",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  it("shows board settings button only for MANAGER and opens General/Columns tabs", async () => {
    mockRole = "DEVELOPER";
    mockApiRequest.mockResolvedValueOnce(sampleResponse);
    const { unmount } = render(<Page />);
    await screen.findByText("Implementar Kanban");
    expect(screen.queryByRole("button", { name: "Configurar quadro" })).not.toBeInTheDocument();
    unmount();

    mockRole = "MANAGER";
    const boardWithColDesc = {
      ...sampleResponse,
      boards: sampleResponse.boards.map((b) => ({
        ...b,
        columns: b.columns.map((c, idx) => (idx === 0 ? { ...c, description: "Backlog inicial" } : c)),
      })),
    };
    mockApiRequest
      .mockResolvedValueOnce(boardWithColDesc)
      .mockResolvedValueOnce({ columns: boardWithColDesc.boards[0]!.columns, restored_items: 2, restore_errors: 0 })
      .mockResolvedValueOnce(boardWithColDesc);
    render(<Page />);
    const cfgBtn = await screen.findByRole("button", { name: "Configurar quadro" });
    fireEvent.click(cfgBtn);
    expect(screen.getByText("Geral")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Colunas (Status)" }));
    expect(screen.getByRole("button", { name: /Nova coluna/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Salvar colunas/i }));
    await waitFor(() => {
      expect(mockApiRequest).toHaveBeenCalledWith(
        "/api/v1/projects/p1/github/boards/PVT_1/columns",
        expect.objectContaining({
          method: "PATCH",
          body: expect.stringContaining(`"description":"Backlog inicial"`),
        }),
      );
    });
  });

  it("validates oauth return_to path strictly", () => {
    expect(extractBoardsReturnToPath("/projects/abc-123/boards")).toBe("abc-123");
    expect(extractBoardsReturnToPath("//evil.com/projects/p1/boards")).toBeNull();
    expect(extractBoardsReturnToPath("/projects/p1/boards?next=evil")).toBeNull();
    expect(extractBoardsReturnToPath("/projects/../admin/boards")).toBeNull();
    expect(extractBoardsReturnToPath(null)).toBeNull();
  });
});
