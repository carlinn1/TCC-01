import { useEffect, useRef, useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { z } from "zod";
import { extractBoardsReturnToPath } from "@/components/boards-dialogs";
import { apiRequest } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";

export const Route = createFileRoute("/auth/github/callback")({
  validateSearch: z.object({
    code: z.string().optional(),
    state: z.string().optional(),
    error: z.string().optional(),
    error_description: z.string().optional(),
  }),
  component: GitHubCallbackPage,
});

interface GitHubExchangeResponse {
  mode?: "connect";
  token?: string;
  user: {
    id: string;
    name: string;
    email: string;
    role: Role;
    avatar_data_url?: string;
    github_username?: string;
    github_connected?: boolean;
  };
}

function GitHubCallbackPage() {
  const search = Route.useSearch();
  const navigate = useNavigate();
  const { applyOAuthSession, applyGitHubConnectedUser } = useDemo();
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const executedRef = useRef(false);

  useEffect(() => {
    if (executedRef.current) return;
    executedRef.current = true;

    // GF-03b/c & WIRE-01: read and unconditionally clear return_to using shared validator.
    const rawReturnTo = window.sessionStorage.getItem("tatica.oauth_return_to");
    window.sessionStorage.removeItem("tatica.oauth_return_to");
    const returnProjectId = extractBoardsReturnToPath(rawReturnTo);

    if (search.error) {
      setErrorMsg(search.error_description ?? "Autorização cancelada no GitHub.");
      return;
    }
    const expectedState = window.sessionStorage.getItem("tatica.oauth_state.github");
    window.sessionStorage.removeItem("tatica.oauth_state.github");
    if (!search.code || !search.state || !expectedState || expectedState !== search.state) {
      setErrorMsg("Estado OAuth inválido ou expirado. Tente conectar novamente.");
      return;
    }

    void apiRequest<GitHubExchangeResponse>("/api/v1/auth/oauth/github/exchange", {
      method: "POST",
      body: JSON.stringify({ code: search.code, state: search.state }),
    })
      .then((res) => {
        if (res.mode === "connect") {
          applyGitHubConnectedUser(res.user);
          if (returnProjectId) {
            void navigate({ to: "/projects/$projectId/boards", params: { projectId: returnProjectId } });
            return;
          }
          void navigate({ to: "/profile" });
          return;
        }
        if (res.token) {
          applyOAuthSession(res.token, res.user);
          void navigate({ to: "/projects" });
          return;
        }
        setErrorMsg("Resposta inválida do servidor OAuth.");
      })
      .catch((err: unknown) => {
        setErrorMsg(err instanceof Error ? err.message : "Falha ao autenticar com o GitHub.");
      });
  }, [search, navigate, applyOAuthSession, applyGitHubConnectedUser]);

  return (
    <main className="flex min-h-screen items-center justify-center bg-background p-6">
      <div className="w-full max-w-md rounded-xl border bg-card p-6 text-center">
        <h1 className="text-base font-semibold">Conectando com GitHub…</h1>
        {errorMsg ? (
          <div className="mt-4 space-y-4">
            <p className="text-xs text-destructive" role="alert">{errorMsg}</p>
            <button type="button" onClick={() => void navigate({ to: "/login" })} className="rounded-lg bg-primary px-4 py-2 text-xs font-medium text-primary-foreground">
              Voltar ao acesso
            </button>
          </div>
        ) : (
          <p className="mt-2 text-xs text-muted-foreground">Validando credenciais e preparando seu workspace governado.</p>
        )}
      </div>
    </main>
  );
}
