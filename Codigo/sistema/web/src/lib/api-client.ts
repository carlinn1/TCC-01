export class ApiError extends Error {
  status: number;
  retryAfterSeconds?: number | undefined;
  code?: string | undefined;
  payload?: Record<string, unknown> | undefined;

  constructor(
    status: number,
    message: string,
    retryAfterSeconds?: number | undefined,
    code?: string | undefined,
    payload?: Record<string, unknown> | undefined,
  ) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.retryAfterSeconds = retryAfterSeconds;
    this.code = code;
    this.payload = payload;
  }
}

const configuredBaseUrl = import.meta.env["VITE_API_BASE_URL"] as string | undefined;
export const apiBaseUrl = configuredBaseUrl?.replace(/\/$/, "") ?? "";
export const isMockMode = apiBaseUrl.length === 0;

export async function apiRequest<T>(path: string, init: RequestInit = {}): Promise<T> {
  if (isMockMode) throw new ApiError(503, "O cliente HTTP está indisponível no modo demonstração.");
  const token = window.localStorage.getItem("tatica.jwt");
  const response = await fetch(`${apiBaseUrl}${path}`, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...init.headers,
    },
  });

  if (response.status === 401) {
    const isCredentialCall =
      path.startsWith("/api/v1/auth/login") ||
      path.startsWith("/api/v1/auth/register") ||
      path.startsWith("/api/v1/auth/oauth/") ||
      (path === "/api/v1/users/me" && init.method === "PATCH");
    const body = await response.json().catch(() => null) as { message?: string } | null;
    if (!isCredentialCall) {
      window.localStorage.removeItem("tatica.jwt");
      window.localStorage.removeItem("tatica.session");
      window.dispatchEvent(new CustomEvent("tatica:unauthorized"));
    }
    throw new ApiError(401, body?.message ?? "Sua sessão expirou. Entre novamente.");
  }
  if (response.status === 403) {
    const body = await response.json().catch(() => null) as Record<string, unknown> | null;
    const msg =
      (typeof body?.["message"] === "string" && body["message"]) ||
      (typeof body?.["error"] === "string" && body["error"]) ||
      "Esta ação exige o papel MANAGER.";
    const code = typeof body?.["code"] === "string" ? body["code"] : undefined;
    throw new ApiError(403, msg, undefined, code, body ?? undefined);
  }
  if (!response.ok) {
    const body = await response.json().catch(() => null) as Record<string, unknown> | null;
    const retryAfter = typeof body?.["retry_after_seconds"] === "number" ? body["retry_after_seconds"] : undefined;
    const msg =
      (typeof body?.["message"] === "string" && body["message"]) ||
      (typeof body?.["error"] === "string" && body["error"]) ||
      "Não foi possível concluir a solicitação.";
    const code = typeof body?.["code"] === "string" ? body["code"] : undefined;
    throw new ApiError(response.status, msg, retryAfter, code, body ?? undefined);
  }
  return await response.json() as T;
}
