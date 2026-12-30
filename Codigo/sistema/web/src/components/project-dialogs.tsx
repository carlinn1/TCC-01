import { useId, useState, type FormEvent } from "react";
import { GitBranch, LockKeyhole, Plus, Pencil } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Slider } from "@/components/ui/slider";
import { useDemo } from "@/lib/demo-store";
import { can } from "@/lib/governance";
import type { Task, TaskStatus } from "@/lib/demo-types";

function FormError({ message }: { message: string | null }) {
  if (!message) return null;
  return <div role="alert" className="rounded-lg border border-destructive/25 bg-danger-soft px-3 py-2.5 text-xs leading-5 text-destructive">{message}</div>;
}

export function NewProjectDialog() {
  const { session, createProject } = useDemo();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [targetDays, setTargetDays] = useState("20");
  const [cRev, setCRev] = useState(0.8);
  const [lambda, setLambda] = useState("4");
  const [error, setError] = useState<string | null>(null);
  const id = useId();
  const allowed = can(session?.role ?? null, "CREATE_PROJECT");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    try {
      createProject({ name, targetDays: Number(targetDays), cRev, lambda: Number(lambda) });
      setOpen(false);
      setName("");
      toast.success("Projeto criado. Adicione tarefas para iniciar a primeira simulação.");
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Não foi possível criar o projeto.");
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button disabled={!allowed} title={!allowed ? "Apenas MANAGER pode criar projetos" : undefined}>
          {allowed ? <Plus /> : <LockKeyhole />} Novo projeto
        </Button>
      </DialogTrigger>
      <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-[520px] sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
          <DialogTitle>Novo projeto</DialogTitle>
          <DialogDescription>Defina a meta contratual e os parâmetros iniciais do motor probabilístico.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="min-h-0 min-w-0 flex-1 space-y-5 overflow-y-auto overflow-x-hidden pr-0.5" id={`${id}-form`}>
          <div className="space-y-2">
            <Label htmlFor={`${id}-name`}>Nome do projeto</Label>
            <Input id={`${id}-name`} value={name} onChange={(event) => setName(event.target.value)} placeholder="Ex.: Modernização do atendimento" maxLength={200} required autoFocus className="text-base sm:text-sm" />
            <p className="text-right text-[10px] text-muted-foreground">{name.length}/200</p>
          </div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor={`${id}-target`}>Meta (dias úteis)</Label>
              <Input id={`${id}-target`} type="number" min="0.5" step="0.5" value={targetDays} onChange={(event) => setTargetDays(event.target.value)} required className="font-mono text-base sm:text-sm" />
            </div>
            <div className="space-y-2">
              <Label htmlFor={`${id}-lambda`}>Lambda (λ)</Label>
              <Input id={`${id}-lambda`} type="number" min="0.1" step="0.1" value={lambda} onChange={(event) => setLambda(event.target.value)} required className="font-mono text-base sm:text-sm" />
            </div>
          </div>
          <div className="space-y-3 rounded-lg border bg-secondary/40 p-4">
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor={`${id}-crev`}>Confiança de revisão (c_rev)</Label>
              <span className="font-mono text-sm font-semibold text-primary">{cRev.toFixed(2)}</span>
            </div>
            <Slider id={`${id}-crev`} min={0.5} max={0.95} step={0.05} value={[cRev]} onValueChange={(values) => setCRev(values[0] ?? 0.8)} />
            <div className="flex justify-between font-mono text-[10px] text-muted-foreground"><span>0,50</span><span>0,95</span></div>
          </div>
          <FormError message={error} />
        </form>
        <DialogFooter className="shrink-0 gap-2 sm:gap-0">
          <Button type="button" variant="outline" onClick={() => setOpen(false)}>Cancelar</Button>
          <Button type="submit" form={`${id}-form`}>Criar projeto</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function NewTaskDialog({ projectId, nextKey, task }: { projectId: string; nextKey: number; task?: Task }) {
  const { state, session, createTask } = useDemo();
  const [open, setOpen] = useState(false);
  const [externalKey, setExternalKey] = useState(task?.externalKey ?? `#${nextKey}`);
  const [title, setTitle] = useState(task?.titleSanitized ?? "");
  const [status, setStatus] = useState<TaskStatus>(task?.status ?? "TODO");
  const [progress, setProgress] = useState(String(task?.progress ?? 0));
  const [optimistic, setOptimistic] = useState(String(task?.optimistic ?? 1));
  const [mostLikely, setMostLikely] = useState(String(task?.mostLikely ?? 2));
  const [pessimistic, setPessimistic] = useState(String(task?.pessimistic ?? 4));
  const [error, setError] = useState<string | null>(null);
  const id = useId();
  const effectiveRole = state.projects.find((p) => p.id === projectId)?.userRole ?? session?.role ?? null;
  const allowed = can(effectiveRole, "EDIT_TASKS");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    try {
      createTask({
        projectId, externalKey, title, status, progress: Number(progress),
        optimistic: Number(optimistic), mostLikely: Number(mostLikely), pessimistic: Number(pessimistic),
      }, task?.id);
      setOpen(false);
      if (!task) setTitle("");
      setExternalKey(`#${nextKey + 1}`);
      toast.success(task ? "Tarefa atualizada. O cenário está desatualizado." : "Tarefa criada. O cenário foi marcado como desatualizado.");
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Não foi possível criar a tarefa.");
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button size="sm" disabled={!allowed} title={!allowed ? "Perfil AUDITOR é somente leitura" : undefined}>
          {allowed ? task ? <Pencil /> : <Plus /> : <LockKeyhole />}{task ? "Editar tarefa" : "Nova tarefa"}
        </Button>
      </DialogTrigger>
      <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-[580px] sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
          <DialogTitle>{task ? "Editar tarefa na WBS" : "Nova tarefa na WBS"}</DialogTitle>
          <DialogDescription>Informe a estimativa PERT em dias úteis. A tarefa entra na próxima versão do estado.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="min-h-0 min-w-0 flex-1 space-y-5 overflow-y-auto overflow-x-hidden pr-0.5" id={`${id}-form`}>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-[110px_1fr]">
            <div className="space-y-2">
              <Label htmlFor={`${id}-key`}>Chave externa</Label>
              <Input id={`${id}-key`} value={externalKey} onChange={(event) => setExternalKey(event.target.value)} className="font-mono text-base sm:text-sm" />
            </div>
            <div className="space-y-2">
              <Label htmlFor={`${id}-title`}>Título sanitizado</Label>
              <Input id={`${id}-title`} value={title} onChange={(event) => setTitle(event.target.value)} maxLength={120} placeholder="O que precisa ser entregue?" required className="text-base sm:text-sm" />
            </div>
          </div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label>Status</Label>
              <Select value={status} onValueChange={(value) => setStatus(value as TaskStatus)}>
                <SelectTrigger className="w-full text-base sm:text-sm"><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="TODO">A fazer</SelectItem>
                  <SelectItem value="IN_PROGRESS">Em andamento</SelectItem>
                  <SelectItem value="IN_REVIEW">Em revisão</SelectItem>
                  <SelectItem value="DONE">Concluída</SelectItem>
                  <SelectItem value="CANCELLED">Cancelada</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label htmlFor={`${id}-progress`}>Progresso híbrido (%)</Label>
              <Input id={`${id}-progress`} type="number" min="0" max="100" value={progress} onChange={(event) => setProgress(event.target.value)} className="font-mono text-base sm:text-sm" />
            </div>
          </div>
          <div className="space-y-3 rounded-lg border bg-secondary/40 p-4">
            <div className="text-xs font-semibold">Estimativas PERT-Beta <span className="ml-1 font-normal text-muted-foreground">(dias úteis)</span></div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="space-y-2"><Label htmlFor={`${id}-to`}>Otimista (t_o)</Label><Input id={`${id}-to`} type="number" min="0.1" step="0.1" value={optimistic} onChange={(event) => setOptimistic(event.target.value)} className="font-mono text-base sm:text-sm" /></div>
              <div className="space-y-2"><Label htmlFor={`${id}-tm`}>Mais provável (t_m)</Label><Input id={`${id}-tm`} type="number" min="0.1" step="0.1" value={mostLikely} onChange={(event) => setMostLikely(event.target.value)} className="font-mono text-base sm:text-sm" /></div>
              <div className="space-y-2"><Label htmlFor={`${id}-tp`}>Pessimista (t_p)</Label><Input id={`${id}-tp`} type="number" min="0.1" step="0.1" value={pessimistic} onChange={(event) => setPessimistic(event.target.value)} className="font-mono text-base sm:text-sm" /></div>
            </div>
          </div>
          <FormError message={error} />
        </form>
        <DialogFooter className="shrink-0 gap-2 sm:gap-0">
          <Button type="button" variant="outline" onClick={() => setOpen(false)}>Cancelar</Button>
          <Button type="submit" form={`${id}-form`}>{task ? "Salvar alterações" : "Adicionar tarefa"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function NewDependencyDialog({ projectId, tasks }: { projectId: string; tasks: Task[] }) {
  const { state, session, addDependency } = useDemo();
  const [open, setOpen] = useState(false);
  const [predecessor, setPredecessor] = useState("");
  const [successor, setSuccessor] = useState("");
  const [error, setError] = useState<string | null>(null);
  const effectiveRole = state.projects.find((p) => p.id === projectId)?.userRole ?? session?.role ?? null;
  const allowed = can(effectiveRole, "MANAGE_DEPENDENCIES");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    if (!predecessor || !successor) {
      setError("Selecione a predecessora e a sucessora.");
      return;
    }
    try {
      addDependency(projectId, predecessor, successor);
      setOpen(false);
      setPredecessor("");
      setSuccessor("");
      toast.success("Dependência FS adicionada sem ciclos no DAG.");
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Não foi possível adicionar a dependência.");
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" disabled={!allowed || tasks.length < 2} title={!allowed ? "Apenas MANAGER altera dependências" : undefined}>
          {allowed ? <GitBranch /> : <LockKeyhole />} Nova dependência FS
        </Button>
      </DialogTrigger>
      <DialogContent className="flex max-h-[90dvh] w-[calc(100vw-1.5rem)] flex-col overflow-hidden p-5 sm:max-w-lg sm:p-6">
        <DialogHeader className="min-w-0 shrink-0 pr-12 text-left">
          <DialogTitle>Nova dependência finish-to-start</DialogTitle>
          <DialogDescription>A sucessora só inicia após o término da predecessora. Ciclos são rejeitados pelo DAG.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="min-h-0 min-w-0 flex-1 space-y-5 overflow-y-auto overflow-x-hidden pr-0.5" id="dependency-form">
          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-[1fr_auto_1fr]">
            <div className="min-w-0 space-y-2">
              <Label>Predecessora</Label>
              <Select value={predecessor} onValueChange={setPredecessor}>
                <SelectTrigger className="w-full min-w-0 text-base sm:text-sm"><SelectValue placeholder="Selecione" /></SelectTrigger>
                <SelectContent>{tasks.map((task) => <SelectItem key={task.id} value={task.id}>{task.externalKey} · {task.titleSanitized}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <div className="hidden pb-2 font-mono text-xs text-muted-foreground sm:block">FS →</div>
            <div className="min-w-0 space-y-2">
              <Label>Sucessora</Label>
              <Select value={successor} onValueChange={setSuccessor}>
                <SelectTrigger className="w-full min-w-0 text-base sm:text-sm"><SelectValue placeholder="Selecione" /></SelectTrigger>
                <SelectContent>{tasks.map((task) => <SelectItem key={task.id} value={task.id}>{task.externalKey} · {task.titleSanitized}</SelectItem>)}</SelectContent>
              </Select>
            </div>
          </div>
          <FormError message={error} />
        </form>
        <DialogFooter className="shrink-0 gap-2 sm:gap-0">
          <Button type="button" variant="outline" onClick={() => setOpen(false)}>Cancelar</Button>
          <Button type="submit" form="dependency-form">Adicionar dependência</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
