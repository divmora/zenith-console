import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { Lock, Pencil, Play, Trash2 } from "lucide-react";
import { del, get, post, put } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { ago, when } from "@/format";
import { PERSONAS, type ModelsList, type Repo, type Schedule, type Task } from "@/types";

export default function SchedulesPage() {
  const me = useMe();
  const admin = me.role === "admin";
  const [list, setList] = useState<Schedule[]>([]);
  const [licensed, setLicensed] = useState(true);
  const [repos, setRepos] = useState<Repo[]>([]);
  const [models, setModels] = useState<ModelsList | null>(null);
  const [editing, setEditing] = useState<Schedule | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState<{ text: string; task: string } | null>(null);
  const load = useCallback(() => {
    Promise.all([get<{ schedules: Schedule[]; licensed: boolean }>("/api/v1/schedules"), get<Repo[]>("/api/v1/repos"), get<ModelsList>("/api/v1/models")])
      .then(([s, r, m]) => {
        setList(s.schedules);
        setLicensed(s.licensed);
        setRepos(r);
        setModels(m);
      })
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function run(fn: () => Promise<unknown>) {
    setError("");
    try {
      await fn();
      load();
      return true;
    } catch (e) {
      setError((e as Error).message);
      return false;
    }
  }
  const repoPath = (id: string) => repos.find((r) => r.id === id)?.path ?? "removed repository";

  return (
    <>
      <PageHeader title="Schedules" description="Tasks that start on their own: a persona every night, a dependency check every week. Times are cron expressions in UTC." />
      {!licensed && (
        <div className="mb-4 flex items-start gap-2 rounded-md border bg-muted/50 px-3 py-2 text-sm">
          <Lock className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          Schedules need a Divmora licence with the schedules feature. Saved schedules wait and run again once the licence has it.
        </div>
      )}
      <ErrorNote error={error} />
      {notice && (
        <p className="mb-4 text-sm">
          {notice.text}{" "}
          <Link to={"/tasks/" + notice.task} className="text-primary hover:underline">
            Open the task
          </Link>
        </p>
      )}
      <Card className="mb-6">
        <CardContent>
          {list.length === 0 ? (
            <Empty>No schedules yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Repository</TableHead>
                  <TableHead>When (UTC)</TableHead>
                  <TableHead>Next (your time)</TableHead>
                  <TableHead>Last</TableHead>
                  {admin && <TableHead className="w-28" />}
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((s) => (
                  <TableRow key={s.id} className={s.enabled ? "" : "opacity-60"}>
                    <TableCell>
                      <span className="font-medium">{s.name}</span>
                      <span className="block text-xs text-muted-foreground">{s.persona ? s.persona : "custom task"}{s.approve_plan && ", plan first"}</span>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{repoPath(s.repo_id)}</TableCell>
                    <TableCell className="font-mono text-xs">{s.cron}</TableCell>
                    <TableCell className="text-xs">{s.enabled ? when(s.next_run_at) : "paused"}</TableCell>
                    <TableCell className="text-xs">
                      {s.last_task_id ? (
                        <Link to={"/tasks/" + s.last_task_id} className="text-primary hover:underline">
                          {ago(s.last_run_at)}
                        </Link>
                      ) : (
                        <span className="text-muted-foreground">never</span>
                      )}
                    </TableCell>
                    {admin && (
                      <TableCell className="text-right">
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          title="Run now"
                          aria-label={"Run " + s.name + " now"}
                          disabled={!licensed}
                          onClick={() =>
                            run(async () => {
                              const t = await post<Task>(`/api/v1/schedules/${s.id}/run`);
                              setNotice({ text: `Started ${s.name}.`, task: t.id });
                            })
                          }
                        >
                          <Play />
                        </Button>
                        <Button variant="ghost" size="icon-sm" title="Edit" aria-label={"Edit " + s.name} onClick={() => setEditing(s)}>
                          <Pencil />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          title="Remove"
                          aria-label={"Remove " + s.name}
                          onClick={() => confirm(`Remove ${s.name}?`) && run(() => del("/api/v1/schedules/" + s.id))}
                        >
                          <Trash2 />
                        </Button>
                      </TableCell>
                    )}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
      {admin && licensed && repos.length > 0 && (
        <ScheduleForm
          key={editing?.id ?? "new"}
          repos={repos}
          models={models}
          editing={editing}
          onDone={() => setEditing(null)}
          onSave={(body) => run(() => (editing ? put("/api/v1/schedules/" + editing.id, body) : post("/api/v1/schedules", body)))}
        />
      )}
    </>
  );
}

const EXAMPLES = [
  { cron: "0 2 * * *", label: "every night at 02:00" },
  { cron: "0 6 * * MON", label: "Mondays at 06:00" },
  { cron: "@every 12h", label: "every 12 hours" },
];

function ScheduleForm({
  repos,
  models,
  editing,
  onSave,
  onDone,
}: {
  repos: Repo[];
  models: ModelsList | null;
  editing: Schedule | null;
  onSave: (body: Record<string, unknown>) => Promise<boolean>;
  onDone: () => void;
}) {
  const [name, setName] = useState(editing?.name ?? "");
  const [repoID, setRepoID] = useState(editing?.repo_id ?? repos[0].id);
  const [cron, setCron] = useState(editing?.cron ?? "0 2 * * *");
  const [persona, setPersona] = useState(editing?.persona ?? "sentinel");
  const [text, setText] = useState(editing?.task ?? "");
  const [model, setModel] = useState(editing?.model ?? "");
  const [plan, setPlan] = useState(editing?.approve_plan ?? false);
  const [enabled, setEnabled] = useState(editing?.enabled ?? true);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (await onSave({ name, repo_id: repoID, cron, persona, task: text, model, approve_plan: plan, enabled })) {
      onDone();
      if (!editing) setName("");
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{editing ? `Edit ${editing.name}` : "New schedule"}</CardTitle>
        <CardDescription>A run is skipped while the schedule's previous task is still queued or running.</CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit} className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" htmlFor="s-name">
            <Input id="s-name" value={name} onChange={(e) => setName(e.target.value)} required maxLength={80} placeholder="Nightly security review" />
          </Field>
          <Field label="Repository" htmlFor="s-repo">
            <Select id="s-repo" value={repoID} onChange={(e) => setRepoID(e.target.value)} disabled={!!editing}>
              {repos.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.path}
                </option>
              ))}
            </Select>
          </Field>
          <Field
            label="When (cron, UTC)"
            htmlFor="s-cron"
            hint={
              <>
                For example{" "}
                {EXAMPLES.map((x, i) => (
                  <span key={x.cron}>
                    <button type="button" className="text-primary hover:underline" onClick={() => setCron(x.cron)}>
                      <code>{x.cron}</code>
                    </button>{" "}
                    ({x.label}){i < EXAMPLES.length - 1 ? ", " : ""}
                  </span>
                ))}
                . At most once an hour.
              </>
            }
          >
            <Input id="s-cron" value={cron} onChange={(e) => setCron(e.target.value)} required className="font-mono" />
          </Field>
          <Field label="Persona" htmlFor="s-persona">
            <Select id="s-persona" value={persona} onChange={(e) => setPersona(e.target.value)}>
              <option value="">None</option>
              {PERSONAS.map((p) => (
                <option key={p.name} value={p.name}>
                  {p.title}
                </option>
              ))}
            </Select>
          </Field>
          <div className="sm:col-span-2">
            <Field label="Task" htmlFor="s-task" hint="With a persona, leave empty to run its default task.">
              <Textarea id="s-task" value={text} onChange={(e) => setText(e.target.value)} rows={3} />
            </Field>
          </div>
          {models && models.profiles.length > 0 && (
            <Field label="Model" htmlFor="s-model">
              <Select id="s-model" value={model} onChange={(e) => setModel(e.target.value)}>
                <option value="">Default ({models.default})</option>
                {models.profiles.map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          <div className="flex flex-col justify-end gap-2 text-sm">
            <label className="flex items-center gap-2">
              <input type="checkbox" className="size-4 accent-primary" checked={plan} onChange={(e) => setPlan(e.target.checked)} />
              Review the plan first
            </label>
            <label className="flex items-center gap-2">
              <input type="checkbox" className="size-4 accent-primary" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
              Enabled
            </label>
          </div>
          <div className="flex gap-2 sm:col-span-2">
            <Button type="submit">{editing ? "Save" : "Add schedule"}</Button>
            {editing && (
              <Button type="button" variant="ghost" onClick={onDone}>
                Cancel
              </Button>
            )}
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
