import { useEffect, useId, useState, type FormEvent } from "react";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowRight, CheckCircle2, Eye, EyeOff, Github, LockKeyhole, ShieldCheck, Sparkles } from "lucide-react";
import { z } from "zod";
import { Logo, LogoMark } from "@/components/logo";
import { RoleBadge, showError } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { isMockMode } from "@/lib/api-client";
import { useDemo } from "@/lib/demo-store";
import type { Role } from "@/lib/demo-types";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/login")({
  validateSearch: z.object({ reason: z.string().optional() }),
  head: () => ({ meta: [
    { title: "Acessar · Tática" },
    { name: "description", content: "Acesse o ambiente governado de gestão tática de cronogramas." },
    { property: "og:title", content: "Acessar · Tática" },
    { property: "og:description", content: "Gestão de cronogramas com decisões humanas e IA governada." },
    { property: "og:type", content: "website" }, { name: "twitter:card", content: "summary_large_image" },
  ] }),
  component: LoginPage,
});

const profiles: Array<{ role: Role; name: string; email: string; detail: string }> = [
  { role: "MANAGER", name: "Marina Costa", email: "gestor@tatica.dev", detail: "Aprova e governa a baseline" },
  { role: "DEVELOPER", name: "Lucas Almeida", email: "dev@tatica.dev", detail: "Edita tarefas e acompanha riscos" },
  { role: "AUDITOR", name: "Beatriz Reis", email: "auditor@tatica.dev", detail: "Consulta evidências e integridade" },
];

function LoginPage() {
  const { session, hydrated, login, register, startOAuth, sessionNotice, theme, toggleTheme } = useDemo();
  const search = Route.useSearch();
  const navigate = useNavigate();
  const [mode, setMode] = useState<"login" | "register">("login");
  const [name, setName] = useState("");
  const [role, setRole] = useState<Role>("MANAGER");
  const [email, setEmail] = useState(isMockMode ? "gestor@tatica.dev" : "");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [loading, setLoading] = useState(false);
  const id = useId();

  useEffect(() => {
    if (hydrated && session) void navigate({ to: "/projects" });
  }, [hydrated, session, navigate]);

  const selectRole = (nextRole: Role) => {
    setRole(nextRole);
    if (isMockMode && mode === "login") {
      setEmail(profiles.find((profile) => profile.role === nextRole)?.email ?? "gestor@tatica.dev");
    }
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setLoading(true);
    try {
      if (mode === "register") {
        await register(name, email, password, isMockMode ? role : undefined);
      } else {
        await login(email, password, role);
      }
      await navigate({ to: "/projects" });
    } catch (error) {
      showError(error);
      setLoading(false);
    }
  };

  return (
    <div className="grid min-h-screen bg-background lg:grid-cols-[1.05fr_0.95fr]">
      <section className="surface-grid relative hidden overflow-hidden border-r bg-sidebar p-12 lg:flex lg:flex-col">
        <div className="absolute inset-0 bg-linear-to-br from-accent/60 via-transparent to-background/70" />
        <div className="relative"><Logo /></div>
        <div className="relative my-auto max-w-xl py-16">
          <div className="mb-6 inline-flex items-center gap-2 rounded-full border bg-card px-3 py-1.5 text-[10px] font-semibold uppercase tracking-[0.12em] text-primary"><Sparkles className="h-3.5 w-3.5" />Gêmeo digital governado</div>
          <h1 className="text-[44px] font-semibold leading-[1.08] tracking-[-0.055em]">Decisão sob incerteza.<br /><span className="text-primary">Mudança sob governança.</span></h1>
          <p className="mt-6 max-w-lg text-[15px] leading-7 text-muted-foreground">Antecipe o término do projeto com Monte Carlo e mantenha cada alteração da IA sob controle humano explícito.</p>
          <div className="mt-10 grid max-w-lg grid-cols-3 gap-3">
            {["CPM + PERT-Beta", "100 mil simulações", "Trilha imutável"].map((item) => <div key={item} className="rounded-lg border bg-card/80 p-3 text-[11px] font-medium"><CheckCircle2 className="mb-2 h-4 w-4 text-primary" />{item}</div>)}
          </div>
        </div>
        <div className="relative flex items-center gap-2 text-[10px] text-muted-foreground"><ShieldCheck className="h-4 w-4 text-primary" />TCC · Engenharia de Software · UnB/FCTE</div>
      </section>
      <main className="flex min-h-screen items-center justify-center p-5 sm:p-10">
        <div className="w-full max-w-[440px]">
          <div className="mb-10 flex items-center justify-between"><div className="lg:hidden"><Logo /></div><div className="hidden lg:block"><LogoMark className="h-10 w-10" /></div><Button variant="ghost" size="sm" onClick={toggleTheme}>{theme === "light" ? "Modo escuro" : "Modo claro"}</Button></div>
          <div className="mb-7"><div className="text-[10px] font-semibold uppercase tracking-[0.16em] text-primary">{isMockMode ? "Ambiente de demonstração" : "Acesso governado"}</div><h2 className="mt-2 text-3xl font-semibold tracking-[-0.04em]">Bem-vindo ao Tática</h2><p className="mt-2 text-sm leading-6 text-muted-foreground">{isMockMode ? "Escolha um perfil para explorar as permissões e os fluxos de governança." : "Entre com sua conta ou crie um novo acesso ao workspace."}</p></div>
          {(sessionNotice || search.reason === "session") && <div className="mb-5 rounded-lg border border-warning/30 bg-warning-soft p-3 text-xs leading-5 text-warning" role="alert">{sessionNotice ?? (isMockMode ? "Entre com um perfil demo para acessar o workspace." : "Faça login para acessar o workspace.")}</div>}
          <div className="mb-6 flex gap-2 rounded-lg bg-secondary/60 p-1">
            <button type="button" onClick={() => setMode("login")} className={cn("flex-1 rounded-md py-1.5 text-xs font-medium transition-colors", mode === "login" ? "bg-card shadow-xs" : "text-muted-foreground")}>Entrar</button>
            <button type="button" onClick={() => setMode("register")} className={cn("flex-1 rounded-md py-1.5 text-xs font-medium transition-colors", mode === "register" ? "bg-card shadow-xs" : "text-muted-foreground")}>Criar conta</button>
          </div>
          {isMockMode ? (
            <div className="mb-6 grid gap-2">
              {profiles.map((profile) => (
                <button key={profile.role} type="button" aria-pressed={role === profile.role} onClick={() => selectRole(profile.role)} className={cn("flex items-center gap-3 rounded-xl border p-3 text-left transition-colors", role === profile.role ? "border-primary bg-accent/55" : "bg-card hover:bg-secondary/60")}>
                  <div className={cn("grid h-9 w-9 place-items-center rounded-full text-xs font-semibold", role === profile.role ? "bg-primary text-primary-foreground" : "bg-secondary")}>{profile.name.split(" ").map((part) => part[0]).join("").slice(0, 2)}</div>
                  <div className="min-w-0 flex-1"><div className="flex items-center justify-between gap-2"><span className="text-sm font-medium">{mode === "register" ? profile.role : profile.name}</span><RoleBadge role={profile.role} /></div><div className="mt-1 text-[11px] text-muted-foreground">{profile.detail}</div></div>
                </button>
              ))}
            </div>
          ) : null}
          <form onSubmit={submit} className="space-y-4">
            {mode === "register" && (
              <div className="space-y-2"><Label htmlFor={`${id}-name`}>Nome completo</Label><Input id={`${id}-name`} value={name} onChange={(event) => setName(event.target.value)} required maxLength={120} className="h-10" /></div>
            )}
            <div className="space-y-2"><Label htmlFor={`${id}-email`}>E-mail</Label><Input id={`${id}-email`} type="email" value={email} onChange={(event) => setEmail(event.target.value)} autoComplete="username" required className="h-10" /></div>
            <div className="space-y-2"><Label htmlFor={`${id}-password`}>Senha {mode === "register" ? "(mín. 8 caracteres)" : ""}</Label><div className="relative"><Input id={`${id}-password`} type={showPassword ? "text" : "password"} value={password} onChange={(event) => setPassword(event.target.value)} autoComplete={mode === "register" ? "new-password" : "current-password"} required className="h-10 pr-10 font-mono" /><button type="button" onClick={() => setShowPassword((value) => !value)} aria-label={showPassword ? "Ocultar senha" : "Mostrar senha"} className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground">{showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}</button></div></div>
            <Button type="submit" size="lg" className="w-full" disabled={loading}>{loading ? "Validando…" : mode === "register" ? "Criar conta e entrar" : "Entrar no workspace"}{!loading && <ArrowRight />}</Button>
          </form>
          {!isMockMode && (
            <div className="mt-5 space-y-2.5">
              <div className="relative flex items-center py-1">
                <div className="grow border-t" />
                <span className="mx-3 shrink-0 text-[10px] font-medium uppercase tracking-wider text-muted-foreground">ou continue com</span>
                <div className="grow border-t" />
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <Button type="button" variant="outline" className="h-10 gap-2 text-xs font-medium" disabled={loading} onClick={() => { setLoading(true); void startOAuth("github", "login").catch((err) => { showError(err); setLoading(false); }); }}>
                  <Github className="h-4 w-4" />GitHub
                </Button>
                <Button type="button" variant="outline" className="h-10 gap-2 text-xs font-medium" disabled={loading} onClick={() => { setLoading(true); void startOAuth("google", "login").catch((err) => { showError(err); setLoading(false); }); }}>
                  <span className="font-bold text-primary">G</span>Google
                </Button>
              </div>
            </div>
          )}
          <div className="mt-5 flex items-start gap-2 rounded-lg bg-secondary/60 p-3 text-[10px] leading-4 text-muted-foreground"><LockKeyhole className="mt-0.5 h-3.5 w-3.5 shrink-0" />{isMockMode ? "Demonstração local: use a senha preenchida demo1234. Nenhuma credencial é enviada a um servidor." : "Autenticação JWT HS256 conectada ao servidor Core PM (PostgreSQL 16)."}</div>
        </div>
      </main>
    </div>
  );
}
