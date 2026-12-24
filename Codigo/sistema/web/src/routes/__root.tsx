import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Outlet, Link, createRootRouteWithContext, useRouter, HeadContent, Scripts, type ErrorComponentProps } from "@tanstack/react-router";
import { useEffect, type ReactNode } from "react";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Toaster } from "@/components/ui/sonner";
import { DemoProvider, useDemo } from "@/lib/demo-store";
import appCss from "../styles.css?url";

function NotFoundComponent() {
  return <div className="flex min-h-screen items-center justify-center bg-background px-4"><div className="max-w-md text-center"><div className="font-mono text-xs text-primary">ERRO 404</div><h1 className="mt-3 text-4xl font-semibold tracking-tight">Página não encontrada</h1><p className="mt-3 text-sm leading-6 text-muted-foreground">O endereço não existe ou o conteúdo foi movido.</p><Link to="/" className="mt-6 inline-flex rounded-lg bg-primary px-4 py-2 text-sm font-medium text-primary-foreground">Voltar ao início</Link></div></div>;
}

function ErrorComponent({ error, reset }: ErrorComponentProps) {
  const router = useRouter();
  useEffect(() => { console.error("Root error boundary:", error); }, [error]);
  return <div className="flex min-h-screen items-center justify-center bg-background px-4"><div className="max-w-md text-center"><h1 className="text-xl font-semibold">Não foi possível carregar esta página</h1><p className="mt-3 text-sm leading-6 text-muted-foreground">Recarregue a visualização. Seus dados de demonstração permanecem salvos neste navegador.</p><button onClick={() => { void router.invalidate(); reset(); }} className="mt-6 rounded-lg bg-primary px-4 py-2 text-sm font-medium text-primary-foreground">Tentar novamente</button></div></div>;
}

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  head: () => ({
    meta: [
      { charSet: "utf-8" },
      { name: "viewport", content: "width=device-width, initial-scale=1" },
      { title: "Tática · Gêmeo Digital Governado" },
      { name: "description", content: "Gestão tática de cronogramas com simulação probabilística e governança humana de IA." },
      { property: "og:title", content: "Tática · Gêmeo Digital Governado" },
      { property: "og:description", content: "Decisões de cronograma com CPM, PERT-Beta, Monte Carlo e aprovação humana fail-closed." },
      { property: "og:type", content: "website" },
      { name: "twitter:card", content: "summary_large_image" },
    ],
    links: [{ rel: "stylesheet", href: appCss }, { rel: "icon", href: "/favicon.svg", type: "image/svg+xml" }],
  }),
  shellComponent: RootShell,
  component: RootComponent,
  notFoundComponent: NotFoundComponent,
  errorComponent: ErrorComponent,
});

function RootShell({ children }: { children: ReactNode }) {
  return <html lang="pt-BR"><head><HeadContent /></head><body>{children}<Scripts /></body></html>;
}

function AppToaster() {
  const { theme } = useDemo();
  return <Toaster theme={theme} position="bottom-right" closeButton />;
}

function RootComponent() {
  const { queryClient } = Route.useRouteContext();
  return <QueryClientProvider client={queryClient}><DemoProvider><TooltipProvider><Outlet /><AppToaster /></TooltipProvider></DemoProvider></QueryClientProvider>;
}
