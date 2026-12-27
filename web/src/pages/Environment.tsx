import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, CheckCircle2, Plus, Trash2, XCircle } from "lucide-react";
import { get, post, put } from "@/api";
import { useMe } from "@/App";
import { ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import type { Repo, RepoEnvironment, RepoVariable, SandboxImages, Task } from "@/types";

const SECRET_PREFIX = "ZENITH_REPO_SECRET_";

// A row of the form; key keeps React's rows apart while names are edited.
type Row = { key: number; name: string; secret: boolean; value: string; agent: boolean; set?: boolean };

let nextKey = 0;
const toRow = (v: RepoVariable): Row => ({ key: nextKey++, name: v.name, secret: !!v.secret_env, value: v.secret_env || v.value || "", agent: !!v.agent, set: v.secret_set });
const toVariable = (r: Row): RepoVariable =>
  r.secret ? { name: r.name.trim(), secret_env: r.value.trim(), ...(r.agent && { agent: true }) } : { name: r.name.trim(), value: r.value };

// EnvironmentPage is what a repository's sandboxes need: image, setup script
// and variables.
export default function EnvironmentPage() {
  const { id = "" } = useParams();
  const me = useMe();
  const admin = me.role === "admin";
  const navigate = useNavigate();
  const [repo, setRepo] = useState<Repo | null>(null);
  const [images, setImages] = useState<SandboxImages | null>(null);
  const [image, setImage] = useState("");
  const [script, setScript] = useState("");
  const [rows, setRows] = useState<Row[]>([]);
  const [saved, setSaved] = useState<string | null>(null); // the saved form, as JSON
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const form = JSON.stringify({ image, setup_script: script, variables: rows.map(toVariable) });
  function show(e: RepoEnvironment) {
    const r = e.variables.map(toRow);
    setImage(e.image);
    setScript(e.setup_script);
    setRows(r);
    setSaved(JSON.stringify({ image: e.image, setup_script: e.setup_script, variables: r.map(toVariable) }));
  }
  useEffect(() => {
    Promise.all([get<Repo[]>("/api/v1/repos"), get<SandboxImages>("/api/v1/sandbox-images"), get<RepoEnvironment>(`/api/v1/repos/${id}/environment`)])
      .then(([repos, i, e]) => {
        setRepo(repos.find((r) => r.id === id) ?? null);
        setImages(i);
        show(e);
      })
      .catch((e) => setError(e.message));
  }, [id]);

  const change = (key: number, v: Partial<Row>) => setRows((rs) => rs.map((r) => (r.key === key ? { ...r, ...v } : r)));

  async function save(test: boolean) {
    setBusy(true);
    setError("");
    try {
      if (form !== saved) show(await put<RepoEnvironment>(`/api/v1/repos/${id}/environment`, JSON.parse(form)));
      if (test) {
        const t = await post<Task>(`/api/v1/repos/${id}/test-setup`);
        navigate("/tasks/" + t.id);
        return;
      }
    } catch (e) {
      setError((e as Error).message);
    }
    setBusy(false);
  }

  const back = (
    <Link to="/repos" className="mb-4 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
      <ArrowLeft className="size-4" /> Repositories
    </Link>
  );
  if (saved === null)
    return (
      <>
        {back}
        <ErrorNote error={error} />
      </>
    );
  const dirty = form !== saved;
  return (
    <>
      {back}
      <PageHeader title="Environment" description={<>What the agent needs to build and test <code>{repo?.path}</code>.</>} />
      <form
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          void save(false);
        }}
      >
        <fieldset disabled={!admin || busy} className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle className="text-base">Sandbox</CardTitle>
              <CardDescription>
                The script runs after the clone and before the agent, with bash, in the repository. When a command in it fails, the
                task stops before it calls a model.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-5">
              <Field label="Image" htmlFor="e-image" hint={<>Admins allow images on the <Link to="/repos" className="text-primary hover:underline">Repositories</Link> page.</>}>
                <Select id="e-image" value={image} onChange={(e) => setImage(e.target.value)}>
                  <option value="">Default ({images?.default})</option>
                  {images?.images.map((i) => (
                    <option key={i} value={i}>
                      {i}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="Setup script"
                htmlFor="e-script"
                hint="What it leaves in the repository and the home directory is kept, and used again until the script, the variables, the image or a lock file changes, for at most a week. It has no root access."
              >
                <Textarea
                  id="e-script"
                  value={script}
                  onChange={(e) => setScript(e.target.value)}
                  rows={8}
                  spellCheck={false}
                  placeholder={"npm ci\ngo mod download"}
                  className="font-mono md:text-xs"
                />
              </Field>
            </CardContent>
          </Card>
          <Card>
            <CardHeader>
              <CardTitle className="text-base">Variables</CardTitle>
              <CardDescription>
                For the setup script and the agent's commands. A secret stays in the console's environment, in a variable named{" "}
                <code>{SECRET_PREFIX}…</code> that you name here. Only the setup script gets it, unless you give it to the agent too.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              {rows.map((r) => (
                <div key={r.key} className="grid gap-2 rounded-md border p-3 sm:grid-cols-[1fr_8rem_1.6fr_auto] sm:items-start">
                  <Input aria-label="Name" value={r.name} onChange={(e) => change(r.key, { name: e.target.value })} placeholder="NPM_TOKEN" required className="font-mono" />
                  <Select
                    aria-label="Kind"
                    value={r.secret ? "secret" : "plain"}
                    onChange={(e) => change(r.key, { secret: e.target.value === "secret", value: e.target.value === "secret" ? SECRET_PREFIX : "", agent: false, set: undefined })}
                  >
                    <option value="plain">Value</option>
                    <option value="secret">Secret</option>
                  </Select>
                  <div className="space-y-2">
                    <Input
                      aria-label={r.secret ? "Variable of the console" : "Value"}
                      value={r.value}
                      onChange={(e) => change(r.key, { value: e.target.value, set: undefined })}
                      required={r.secret}
                      className="font-mono"
                    />
                    {r.secret && (
                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                        <label className="flex items-center gap-2" title="The agent's commands can read it, and so can code they run. Leave it off if only the setup script needs it.">
                          <input type="checkbox" className="size-4 accent-primary" checked={r.agent} onChange={(e) => change(r.key, { agent: e.target.checked })} />
                          Give it to the agent too
                        </label>
                        {r.set === undefined ? null : r.set ? (
                          <span className="inline-flex items-center gap-1 text-success">
                            <CheckCircle2 className="size-3.5" /> set
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 text-destructive">
                            <XCircle className="size-3.5" /> not set in the console
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                  {admin && (
                    <Button type="button" variant="ghost" size="icon" aria-label={"Remove " + (r.name || "variable")} title="Remove" onClick={() => setRows(rows.filter((x) => x.key !== r.key))}>
                      <Trash2 />
                    </Button>
                  )}
                </div>
              ))}
              {rows.length === 0 && <p className="text-sm text-muted-foreground">No variables.</p>}
              {admin && (
                <Button type="button" variant="outline" size="sm" onClick={() => setRows([...rows, toRow({ name: "" })])}>
                  <Plus /> Add variable
                </Button>
              )}
            </CardContent>
          </Card>
          <ErrorNote error={error} />
          {admin ? (
            <div className="flex flex-wrap items-center justify-end gap-3">
              <span className="mr-auto text-xs text-muted-foreground">
                A test clones <code>{repo?.default_branch}</code> and runs the script from scratch, without a model.
              </span>
              <Button type="button" variant="outline" onClick={(e) => e.currentTarget.form?.reportValidity() && save(true)}>
                {dirty ? "Save and test setup" : "Test setup"}
              </Button>
              <Button type="submit" disabled={!dirty}>
                Save
              </Button>
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">Only admins can change this.</p>
          )}
        </fieldset>
      </form>
    </>
  );
}
