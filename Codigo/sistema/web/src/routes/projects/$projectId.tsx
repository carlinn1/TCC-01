import { useEffect } from "react";
import { createFileRoute, Link, Outlet } from "@tanstack/react-router";
import { AppShell } from "@/components/app-shell";
import { EmptyState } from "@/components/common";
import { Button } from "@/components/ui/button";
import { useDemo } from "@/lib/demo-store";

export const Route = createFileRoute("/projects/$projectId")({ component: ProjectLayout });

function ProjectLayout() {
  const { projectId } = Route.useParams();
  const { state, session, loadProjectDetails } = useDemo();
  const project = state.projects.find((item) => item.id === projectId);

  useEffect(() => {
    if (projectId && session?.token) {
      void loadProjectDetails(projectId);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectId, session?.token]);

  return <AppShell projectId={projectId}>{project ? <Outlet /> : <EmptyState title="Projeto não encontrado" description="O projeto pode ter sido removido ou o endereço está incorreto." action={<Button asChild><Link to="/projects">Ver projetos</Link></Button>} />}</AppShell>;
}
