export class ApiError extends Error {
  status: number;
  retryAfterSeconds?: number | undefined;

  constructor(status: number, message: string, retryAfterSeconds?: number | undefined) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.retryAfterSeconds = retryAfterSeconds;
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
    const body = await response.json().catch(() => null) as { message?: string } | null;
    throw new ApiError(403, body?.message ?? "Esta ação exige o papel MANAGER.");
  }
  if (!response.ok) {
    const body = await response.json().catch(() => null) as { message?: string; error?: string; retry_after_seconds?: number } | null;
    const retryAfter = typeof body?.retry_after_seconds === "number" ? body.retry_after_seconds : undefined;
    throw new ApiError(response.status, body?.message ?? body?.error ?? "Não foi possível concluir a solicitação.", retryAfter);
  }
  return await response.json() as T;
}
