import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { get, post } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { PERSONAS, type ModelsList, type Repo, type Task } from "@/types";

export default function NewTaskPage() {
  const me = useMe();
  const navigate = useNavigate();
  const [repos, setRepos] = useState<Repo[] | null>(null);
  const [repoID, setRepoID] = useState("");
  const [branch, setBranch] = useState("");
  const [text, setText] = useState("");
  const [persona, setPersona] = useState("");
  const [model, setModel] = useState("");
  const [approvePlan, setApprovePlan] = useState(false);
  const [models, setModels] = useState<ModelsList | null>(null);
  useEffect(() => {
    get<ModelsList>("/api/v1/models")
      .then(setModels)
      .catch(() => undefined);
  }, []);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    get<Repo[]>("/api/v1/repos")
      .then((r) => {
        setRepos(r);
        if (r.length > 0) setRepoID(r[0].id);
      })
      .catch((e) => setError(e.message));
  }, []);
  const repo = repos?.find((r) => r.id === repoID);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const t = await post<Task>("/api/v1/tasks", { repo_id: repoID, base_branch: branch.trim(), task: text, persona, model: model.trim(), approve_plan: approvePlan });
      navigate("/tasks/" + t.id);
    } catch (err) {
      setError((err as Error).message);
      setBusy(false);
    }
  }

  if (repos && repos.length === 0) {
    return (
      <>
        <PageHeader title="New task" />
        <Empty>
          No repositories are allowed yet.{" "}
          {me.role === "admin" ? (
            <Link to="/repos" className="text-primary underline-offset-4 hover:underline">
              Add a code host and a repository
            </Link>
          ) : (
            "Ask an admin to add one."
          )}
        </Empty>
      </>
    );
  }

  return (
    <>
      <PageHeader
        title="New task"
        description="The agent works on a fresh copy of the repository in its own sandbox and commits on a new branch. Nothing is pushed."
      />
      <ErrorNote error={error} />
      <Card>
        <CardContent>
          <form onSubmit={submit} className="space-y-5">
            <div className="grid gap-5 sm:grid-cols-[2fr_1fr]">
              <Field label="Repository" htmlFor="repo">
                <Select id="repo" value={repoID} onChange={(e) => setRepoID(e.target.value)} required>
                  {repos?.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.path}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label="Base branch" htmlFor="branch">
                <Input id="branch" value={branch} onChange={(e) => setBranch(e.target.value)} placeholder={repo?.default_branch ?? "main"} />
              </Field>
            </div>
            <Field
              label="Task"
              htmlFor="task"
              hint="Describe the change as you would to a colleague: what, where, and how you'll know it works. With a persona, you can leave this empty to run its default task."
            >
              <Textarea
                id="task"
                value={text}
                onChange={(e) => setText(e.target.value)}
                rows={8}
                maxLength={20000}
                placeholder="Add a /healthz endpoint that returns 200 and the version; cover it with a test."
                autoFocus
              />
            </Field>
            <div className="grid gap-5 sm:grid-cols-2">
              <Field label="Persona" htmlFor="persona" hint="A specialist the agent works as.">
                <Select id="persona" value={persona} onChange={(e) => setPersona(e.target.value)}>
                  <option value="">None</option>
                  {PERSONAS.map((p) => (
                    <option key={p.name} value={p.name}>
                      {p.title}
                    </option>
                  ))}
                </Select>
              </Field>
              {models && models.profiles.length > 0 ? (
                <Field label="Model" htmlFor="model" hint="Fallbacks from the Models page follow it.">
                  <Select id="model" value={model} onChange={(e) => setModel(e.target.value)}>
                    <option value="">Default ({models.default})</option>
                    {models.profiles
                      .filter((p) => p.name !== models.default)
                      .map((p) => (
                        <option key={p.name} value={p.name}>
                          {p.name}: {p.provider}:{p.model}
                        </option>
                      ))}
                  </Select>
                </Field>
              ) : (
                <Field label="Model" htmlFor="model" hint="A zenith model spec. Leave empty for the console's default.">
                  <Input id="model" value={model} onChange={(e) => setModel(e.target.value)} placeholder={models?.legacy_default || "bedrock:<model-id>"} />
                </Field>
              )}
            </div>
            <label className="flex items-start gap-2 text-sm">
              <input type="checkbox" className="mt-0.5 size-4 accent-primary" checked={approvePlan} onChange={(e) => setApprovePlan(e.target.checked)} />
              <span>
                <span className="font-medium">Review the plan first</span>
                <span className="block text-xs text-muted-foreground">
                  The agent only reads the code and proposes a plan; it changes nothing until you approve it or ask for changes.
                </span>
              </span>
            </label>
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" onClick={() => navigate(-1)}>
                Cancel
              </Button>
              <Button type="submit" disabled={busy || !repoID || (!text.trim() && !persona)}>
                {busy ? "Starting…" : "Start task"}
              </Button>
            </div>
          </form>
        </CardContent>
      </Card>
    </>
  );
}
