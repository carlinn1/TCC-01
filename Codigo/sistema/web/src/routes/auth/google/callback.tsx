import { useEffect, useRef, useState } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { z } from "zod";
import { apiRequest } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";

export const Route = createFileRoute("/auth/google/callback")({
  validateSearch: z.object({
    code: z.string().optional(),
    state: z.string().optional(),
    error: z.string().optional(),
    error_description: z.string().optional(),
  }),
  component: GoogleCallbackPage,
});

interface GoogleExchangeResponse {
  token: string;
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

function GoogleCallbackPage() {
  const search = Route.useSearch();
  const navigate = useNavigate();
  const { applyOAuthSession } = useDemo();
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const executedRef = useRef(false);

  useEffect(() => {
    if (executedRef.current) return;
    executedRef.current = true;

    if (search.error) {
      setErrorMsg(search.error_description ?? "Autorização cancelada no Google.");
      return;
    }
    const expectedState = window.sessionStorage.getItem("tatica.oauth_state.google");
    window.sessionStorage.removeItem("tatica.oauth_state.google");
    if (!search.code || !search.state || !expectedState || expectedState !== search.state) {
      setErrorMsg("Estado OAuth inválido ou expirado. Tente entrar novamente.");
      return;
    }

    void apiRequest<GoogleExchangeResponse>("/api/v1/auth/oauth/google/exchange", {
      method: "POST",
      body: JSON.stringify({ code: search.code, state: search.state }),
    })
      .then((res) => {
        applyOAuthSession(res.token, res.user);
        void navigate({ to: "/projects" });
      })
      .catch((err: unknown) => {
        setErrorMsg(err instanceof Error ? err.message : "Falha ao autenticar com o Google.");
      });
  }, [search, navigate, applyOAuthSession]);

  return (
    <main className="flex min-h-screen items-center justify-center bg-background p-6">
      <div className="w-full max-w-md rounded-xl border bg-card p-6 text-center">
        <h1 className="text-base font-semibold">Autenticando com Google…</h1>
        {errorMsg ? (
          <div className="mt-4 space-y-4">
            <p className="text-xs text-destructive" role="alert">{errorMsg}</p>
            <button type="button" onClick={() => void navigate({ to: "/login" })} className="rounded-lg bg-primary px-4 py-2 text-xs font-medium text-primary-foreground">
              Voltar ao acesso
            </button>
          </div>
        ) : (
          <p className="mt-2 text-xs text-muted-foreground">Validando sua conta Google e preparando seu workspace.</p>
        )}
      </div>
    </main>
  );
}
