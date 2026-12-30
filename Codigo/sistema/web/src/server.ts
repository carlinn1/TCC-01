import "./lib/error-capture";

import { consumeLastCapturedError } from "./lib/error-capture";
import { renderErrorPage } from "./lib/error-page";
import { applySecurityHeaders, generateCspNonce } from "./lib/security-headers";

type ServerEntry = {
  fetch: (request: Request, env: unknown, ctx: unknown) => Promise<Response> | Response;
};

let serverEntry: ServerEntry | undefined;

// Cache the loaded module, not the pending import: on Workers a promise shared across
// requests never settles if the request that created it is cancelled.
async function getServerEntry(): Promise<ServerEntry> {
  if (serverEntry) return serverEntry;
  const m = await import("@tanstack/react-start/server-entry");
  serverEntry = (m.default ?? m) as ServerEntry;
  return serverEntry;
}

// h3 swallows in-handler throws into a normal 500 Response with body
// {"unhandled":true,"message":"HTTPError"} — try/catch alone never fires for those.
async function normalizeCatastrophicSsrResponse(response: Response): Promise<Response> {
  if (response.status < 500) return response;
  const contentType = response.headers.get("content-type") ?? "";
  if (!contentType.includes("application/json")) return response;

  const body = await response.clone().text();
  if (!isH3SwallowedErrorBody(body)) return response;

  console.error(consumeLastCapturedError() ?? new Error(`h3 swallowed SSR error: ${body}`));
  return new Response(renderErrorPage(), {
    status: 500,
    headers: { "content-type": "text/html; charset=utf-8" },
  });
}

function isH3SwallowedErrorBody(body: string): boolean {
  try {
    const payload = JSON.parse(body) as { unhandled?: unknown; message?: unknown };
    return payload.unhandled === true && payload.message === "HTTPError";
  } catch {
    return false;
  }
}

// Hosting compresses every response at the edge. Never compress a body (gzip, brotli,
// CompressionStream) or set content-encoding here or in a server route: the body gets encoded
// twice and renders garbled.
function resolveApiBaseUrl(): string | undefined {
  const fromEnv = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env?.["VITE_API_BASE_URL"];
  return fromEnv ?? (import.meta.env["VITE_API_BASE_URL"] as string | undefined);
}

function injectScriptNonce(html: string, nonce: string): string {
  return html.replace(/<script(?=\s|>)([^>]*)>/gi, (match, attrs: string) => {
    if (/\bnonce\s*=/i.test(attrs) || /\bsrc\s*=/i.test(attrs)) {
      return match;
    }
    return `<script nonce="${nonce}"${attrs}>`;
  });
}

async function finalizeHtmlSecurity(response: Response): Promise<Response> {
  const contentType = response.headers.get("content-type") ?? "";
  const apiBaseUrl = resolveApiBaseUrl();
  if (!contentType.includes("text/html")) {
    return applySecurityHeaders(response, undefined, apiBaseUrl);
  }
  if (response.headers.has("Content-Security-Policy")) {
    return applySecurityHeaders(response, undefined, apiBaseUrl);
  }
  const nonce = generateCspNonce();
  const html = await response.text();
  const noncedHtml = injectScriptNonce(html, nonce);
  const headers = new Headers(response.headers);
  // HTML grew after inserting nonce attributes; drop stale content-length to prevent truncation.
  headers.delete("content-length");
  const noncedResponse = new Response(noncedHtml, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
  return applySecurityHeaders(noncedResponse, nonce, apiBaseUrl);
}

export default {
  async fetch(request: Request, env: unknown, ctx: unknown) {
    try {
      const handler = await getServerEntry();
      const response = await handler.fetch(request, env, ctx);
      const normalized = await normalizeCatastrophicSsrResponse(response);
      return await finalizeHtmlSecurity(normalized);
    } catch (error) {
      console.error(error);
      return applySecurityHeaders(
        new Response(renderErrorPage(), {
          status: 500,
          headers: { "content-type": "text/html; charset=utf-8" },
        }),
        undefined,
        resolveApiBaseUrl(),
      );
    }
  },
};
