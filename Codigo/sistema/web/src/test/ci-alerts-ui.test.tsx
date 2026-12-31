import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CiFailureAlerts } from "@/components/ci-failure-alerts";

describe("CiFailureAlerts (Issue #7 — XSS-safe, safeExternalUrl e compacto quando vazio)", () => {
  it("não ocupa espaço vertical quando não há falhas de CI", () => {
    const { container } = render(<CiFailureAlerts alerts={[]} />);
    expect(container.firstChild).toBeNull();
  });

  it("renderiza workflow em texto puro, bloqueia javascript: e evita style inline", () => {
    const { container } = render(
      <CiFailureAlerts
        alerts={[
          {
            id: "ci-bad",
            workflowName: "Build <script>alert(1)</script>",
            conclusion: "failure",
            prNumber: 42,
            htmlUrl: "javascript:alert(1)",
            observedAt: "2026-12-30T15:00:00Z",
          },
          {
            id: "ci-good",
            workflowName: "Lint",
            conclusion: "timed_out",
            htmlUrl: "https://github.com/carlinn1/TCC-01/actions/runs/5",
            observedAt: "2026-12-30T15:05:00Z",
          },
        ]}
      />,
    );
    expect(screen.getByText("Build <script>alert(1)</script>")).toBeTruthy();
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("[style]")).toBeNull();
    const links = container.querySelectorAll("a");
    expect(links.length).toBe(1);
    expect(links[0]?.getAttribute("href")).toBe("https://github.com/carlinn1/TCC-01/actions/runs/5");
    expect(links[0]?.getAttribute("rel")).toBe("noopener noreferrer");
  });
});
