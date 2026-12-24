import { createFileRoute, redirect } from "@tanstack/react-router";

export const Route = createFileRoute("/")({
  beforeLoad: () => { throw redirect({ to: "/projects" }); },
  head: () => ({ meta: [
    { title: "Tática · Gestão tática de cronogramas" },
    { name: "description", content: "Simulação probabilística e governança de mudanças para cronogramas de software." },
    { property: "og:title", content: "Tática · Gestão tática de cronogramas" },
    { property: "og:description", content: "Simulação probabilística e governança de mudanças para cronogramas de software." },
    { property: "og:type", content: "website" },
    { name: "twitter:card", content: "summary_large_image" },
  ] }),
});
