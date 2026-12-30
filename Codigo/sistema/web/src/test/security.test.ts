import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { applySecurityHeaders, buildCspHeader, generateCspNonce, safeExternalUrl } from "@/lib/security-headers";
import { renderErrorPage } from "@/lib/error-page";

describe("security-headers and safeExternalUrl (RNF04)", () => {
  it("generates unique cryptographic nonces per request", () => {
    const a = generateCspNonce();
    const b = generateCspNonce();
    expect(a.length).toBeGreaterThanOrEqual(16);
    expect(a).not.toBe(b);
  });

  it("builds strict CSP with nonce, base-uri self, frame-ancestors none, and without strict-dynamic", () => {
    const csp = buildCspHeader("abc123", "http://localhost:8080/api");
    expect(csp).toContain("script-src 'self' 'nonce-abc123'");
    expect(csp).not.toContain("'strict-dynamic'");
    expect(csp).toContain("style-src 'self' 'unsafe-inline'");
    expect(csp).toContain("connect-src 'self' http://localhost:8080");
    expect(csp).toContain("base-uri 'self'");
    expect(csp).toContain("frame-ancestors 'none'");
    expect(csp).toContain("object-src 'none'");
  });

  it("applies hardening headers idempotently without overwriting an existing CSP", () => {
    const first = applySecurityHeaders(new Response("ok"), "nonce-1");
    expect(first.headers.get("Content-Security-Policy")).toContain("'nonce-nonce-1'");
    expect(first.headers.get("X-Content-Type-Options")).toBe("nosniff");
    expect(first.headers.get("X-Frame-Options")).toBe("DENY");
    expect(first.headers.get("Referrer-Policy")).toBe("strict-origin-when-cross-origin");

    const second = applySecurityHeaders(first, "nonce-2");
    expect(second.headers.get("Content-Security-Policy")).toContain("'nonce-nonce-1'");
    expect(second.headers.get("Content-Security-Policy")).not.toContain("'nonce-nonce-2'");
  });

  it("validates external URLs using URL parser and blocks dangerous schemes", () => {
    expect(safeExternalUrl("https://github.com/carlinn1/TCC-01")).toBe("https://github.com/carlinn1/TCC-01");
    expect(safeExternalUrl("http://localhost:3000/test")).toBe("http://localhost:3000/test");
    expect(safeExternalUrl("javascript:alert(1)")).toBeNull();
    expect(safeExternalUrl("JAVASCRIPT:alert(1)")).toBeNull();
    expect(safeExternalUrl("data:text/html,<script>alert(1)</script>")).toBeNull();
    expect(safeExternalUrl("not a url")).toBeNull();
    expect(safeExternalUrl("")).toBeNull();
  });

  it("renders error page in pt-BR without inline onclick or style tags", () => {
    const html = renderErrorPage();
    expect(html).toContain('lang="pt-BR"');
    expect(html).not.toMatch(/onclick\s*=/i);
    expect(html).not.toMatch(/<style[\s>]/i);
    expect(html).toContain('href=""');
  });

  it("avoids inline style attributes in milestones route (BDD-06 CSP)", () => {
    const src = readFileSync(resolve(__dirname, "../routes/projects/$projectId/milestones.tsx"), "utf8");
    expect(src).not.toContain("style={{");
    expect(src).toContain('role="progressbar"');
  });
});
