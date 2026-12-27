import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { CheckCircle2, Trash2, XCircle } from "lucide-react";
import { del, get, patch, post, put } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { Host, Repo, SandboxImages } from "@/types";

export default function ReposPage() {
  const me = useMe();
  const admin = me.role === "admin";
  const [hosts, setHosts] = useState<Host[]>([]);
  const [repos, setRepos] = useState<Repo[]>([]);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    Promise.all([get<Host[]>("/api/v1/hosts"), get<Repo[]>("/api/v1/repos")])
      .then(([h, r]) => {
        setHosts(h);
        setRepos(r);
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

  const hostName = (id: string) => hosts.find((h) => h.id === id)?.name ?? "removed host";
  return (
    <>
      <PageHeader title="Repositories" description="The code hosts the console clones from, and the repositories tasks may run on." />
      <ErrorNote error={error} />
      <Card className="mb-6">
        <CardHeader>
          <CardTitle className="text-base">Code hosts</CardTitle>
          <CardDescription>
            The token stays in the console's environment: a host names the variable that holds it. Only the clone and the
            step that opens the pull request use it; the agent never sees it.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {hosts.length === 0 ? (
            <Empty>No code host yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Address</TableHead>
                  <TableHead>Token</TableHead>
                  {admin && <TableHead className="w-10" />}
                </TableRow>
              </TableHeader>
              <TableBody>
                {hosts.map((h) => (
                  <TableRow key={h.id}>
                    <TableCell>
                      {h.name}
                      {h.name !== (h.platform === "github" ? "GitHub" : "GitLab") && (
                        <span className="ml-1 text-xs text-muted-foreground">{h.platform === "github" ? "GitHub" : "GitLab"}</span>
                      )}
                    </TableCell>
                    <TableCell className="font-mono text-xs">{h.base_url}</TableCell>
                    <TableCell className="text-xs">
                      <span className="inline-flex items-center gap-1">
                        {h.token_set ? <CheckCircle2 className="size-3.5 text-success" /> : <XCircle className="size-3.5 text-destructive" />}
                        <code>{h.token_env}</code>
                        {!h.token_set && <span className="text-destructive">not set</span>}
                      </span>
                    </TableCell>
                    {admin && (
                      <TableCell>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={"Remove " + h.name}
                          title={"Remove " + h.name}
                          onClick={() => confirm(`Remove ${h.name}?`) && run(() => del("/api/v1/hosts/" + h.id))}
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
          {hosts.some((h) => h.webhook_url) && <WebhookHelp hosts={hosts} />}
          {admin && <AddHost onAdd={(body) => run(() => post("/api/v1/hosts", body))} />}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">Allowed repositories</CardTitle>
          <CardDescription>Tasks can run only on these.</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {repos.length === 0 ? (
            <Empty>No repository is allowed yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Repository</TableHead>
                  <TableHead>Default branch</TableHead>
                  <TableHead>Host</TableHead>
                  <TableHead>Options</TableHead>
                  <TableHead>Sandbox</TableHead>
                  {admin && <TableHead className="w-10" />}
                </TableRow>
              </TableHeader>
              <TableBody>
                {repos.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="font-mono text-xs">{r.path}</TableCell>
                    <TableCell className="font-mono text-xs">{r.default_branch}</TableCell>
                    <TableCell className="text-xs">{hostName(r.host_id)}</TableCell>
                    <TableCell className="space-y-1 text-xs">
                      <RepoOption
                        checked={r.fix_ci}
                        disabled={!admin}
                        title="When CI fails on a pull request the console opened, start a task that fixes it on the same branch: at most two tries."
                        onChange={(v) => run(() => patch("/api/v1/repos/" + r.id, { fix_ci: v }))}
                      >
                        Fix failing CI
                      </RepoOption>
                      <RepoOption
                        checked={r.all_review_comments}
                        disabled={!admin}
                        title="Every new review comment on the code of a pull request the console opened starts a task, from people with write access. When off, only comments that start with /zenith do."
                        onChange={(v) => run(() => patch("/api/v1/repos/" + r.id, { all_review_comments: v }))}
                      >
                        Act on every review comment
                      </RepoOption>
                    </TableCell>
                    <TableCell className="text-xs">
                      <Link to={`/repos/${r.id}/environment`} className="text-primary hover:underline" aria-label={"Environment of " + r.path}>
                        Environment
                      </Link>
                    </TableCell>
                    {admin && (
                      <TableCell>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={"Remove " + r.path}
                          onClick={() => confirm(`Stop allowing ${r.path}? Its past tasks are kept; its schedules and findings are deleted.`) && run(() => del("/api/v1/repos/" + r.id))}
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
          {admin && hosts.length > 0 && <AddRepo hosts={hosts} onAdd={(body) => run(() => post("/api/v1/repos", body))} />}
          {!admin && (
            <p className="text-xs text-muted-foreground">
              Only admins can change these. <Link to="/tasks/new" className="text-primary hover:underline">Start a task</Link>
            </p>
          )}
        </CardContent>
      </Card>
      <SandboxImagesCard admin={admin} />
    </>
  );
}

// SandboxImagesCard is the list of images that a repository's environment can
// use.
function SandboxImagesCard({ admin }: { admin: boolean }) {
  const [data, setData] = useState<SandboxImages | null>(null);
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    get<SandboxImages>("/api/v1/sandbox-images")
      .then(setData)
      .catch((e) => setError(e.message));
  }, []);
  async function save(images: string[]) {
    setError("");
    try {
      setData(await put<SandboxImages>("/api/v1/sandbox-images", { images }));
      return true;
    } catch (e) {
      setError((e as Error).message);
      return false;
    }
  }
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (await save([...data!.images, name.trim()])) setName("");
  }
  return (
    <Card className="mt-6">
      <CardHeader>
        <CardTitle className="text-base">Sandbox images</CardTitle>
        <CardDescription>
          The images a repository can pick on its Environment page. Build them from zenith's image and add your tools. The
          clone and the step that opens the pull request run in them too, with the code host's token, so add only images you trust.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <ErrorNote error={error} />
        {data && (
          <ul className="divide-y rounded-md border text-sm">
            <li className="flex min-h-10 items-center gap-2 px-3 py-1">
              <code className="min-w-0 flex-1 text-xs break-all">{data.default}</code>
              <span className="text-xs text-muted-foreground">default</span>
            </li>
            {data.images.map((i) => (
              <li key={i} className="flex min-h-10 items-center gap-2 px-3 py-1">
                <code className="min-w-0 flex-1 text-xs break-all">{i}</code>
                {admin && (
                  <Button variant="ghost" size="icon-sm" aria-label={"Remove " + i} title={"Remove " + i} onClick={() => save(data.images.filter((x) => x !== i))}>
                    <Trash2 />
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
        {admin && data && (
          <form onSubmit={submit} className="flex flex-wrap items-end gap-3">
            <div className="min-w-64 flex-1">
              <Field label="Image" htmlFor="s-image">
                <Input id="s-image" value={name} onChange={(e) => setName(e.target.value)} placeholder="registry.example.com/zenith-php:1.0" required className="font-mono" />
              </Field>
            </div>
            <Button type="submit">Allow</Button>
          </form>
        )}
      </CardContent>
    </Card>
  );
}

function RepoOption({ checked, disabled, title, onChange, children }: { checked: boolean; disabled: boolean; title: string; onChange: (v: boolean) => void; children: ReactNode }) {
  return (
    <label className="flex items-center gap-2" title={title}>
      <input type="checkbox" className="size-4 accent-primary" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      {children}
    </label>
  );
}

function WebhookHelp({ hosts }: { hosts: Host[] }) {
  return (
    <div className="space-y-3 rounded-md border bg-muted/40 p-3 text-sm">
      <p className="font-medium">Start tasks from issues and review comments</p>
      <p className="text-muted-foreground">
        Add the webhook below to each repository (or organisation / group), with the secret from the named variable. Then add
        the <code>{hosts[0].trigger_label ?? "zenith"}</code> label to an issue, or comment <code>/zenith what to do</code>{" "}
        (<code>/zenith plan …</code> to review a plan first, <code>/zenith sentinel</code> for a persona). Only people with
        write access can start a task. The console comments on the issue as the task goes.
      </p>
      <p className="text-muted-foreground">
        On a pull request the console opened, a comment that starts with <code>/zenith</code> asks for a change there: Zenith
        adds a commit and replies.
      </p>
      {hosts
        .filter((h) => h.webhook_url)
        .map((h) => (
          <div key={h.id} className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-medium">{h.name}</span>
              {h.webhook_secret_set ? (
                <span className="inline-flex items-center gap-1 text-xs text-success">
                  <CheckCircle2 className="size-3.5" /> <code>{h.webhook_secret_env}</code> set
                </span>
              ) : (
                <span className="inline-flex items-center gap-1 text-xs text-destructive">
                  <XCircle className="size-3.5" /> <code>{h.webhook_secret_env}</code> not set
                </span>
              )}
            </div>
            <Input readOnly value={h.webhook_url} className="font-mono text-xs" onFocus={(e) => e.target.select()} />
            <p className="text-xs text-muted-foreground">
              {h.platform === "github"
                ? "GitHub: content type application/json; events: Issues, Issue comments and Pull request reviews."
                : "GitLab: trigger on Issues events and Comments; put the secret in Secret token."}
            </p>
          </div>
        ))}
    </div>
  );
}

function AddHost({ onAdd }: { onAdd: (body: Record<string, string>) => Promise<boolean> }) {
  const [platform, setPlatform] = useState("github");
  const [name, setName] = useState("GitHub");
  const [baseURL, setBaseURL] = useState("https://github.com");
  const [tokenEnv, setTokenEnv] = useState("GITHUB_TOKEN");
  const [apiURL, setAPIURL] = useState("");
  const [hookEnv, setHookEnv] = useState("GITHUB_WEBHOOK_SECRET");
  function pick(p: string) {
    setPlatform(p);
    if (p === "github") {
      setName("GitHub");
      setBaseURL("https://github.com");
      setTokenEnv("GITHUB_TOKEN");
      setHookEnv("GITHUB_WEBHOOK_SECRET");
    } else {
      setName("GitLab");
      setBaseURL("https://gitlab.com");
      setTokenEnv("GITLAB_TOKEN");
      setHookEnv("GITLAB_WEBHOOK_SECRET");
    }
  }
  async function submit(e: FormEvent) {
    e.preventDefault();
    await onAdd({ platform, name: name.trim(), base_url: baseURL.trim(), api_url: apiURL.trim(), token_env: tokenEnv.trim(), webhook_secret_env: hookEnv.trim() });
  }
  return (
    <form onSubmit={submit} className="grid gap-3 rounded-md border p-3 sm:grid-cols-[auto_1fr_1.4fr_1fr_auto] sm:items-end">
      <Field label="Platform" htmlFor="h-platform">
        <Select id="h-platform" value={platform} onChange={(e) => pick(e.target.value)}>
          <option value="github">GitHub</option>
          <option value="gitlab">GitLab</option>
        </Select>
      </Field>
      <Field label="Name" htmlFor="h-name">
        <Input id="h-name" value={name} onChange={(e) => setName(e.target.value)} required />
      </Field>
      <Field label="Address" htmlFor="h-url">
        <Input id="h-url" value={baseURL} onChange={(e) => setBaseURL(e.target.value)} required />
      </Field>
      <Field label="Token variable" htmlFor="h-env">
        <Input id="h-env" value={tokenEnv} onChange={(e) => setTokenEnv(e.target.value)} required className="font-mono" />
      </Field>
      <Button type="submit">Add host</Button>
      <div className="sm:col-span-2">
        <Field label="Webhook secret variable (optional)" htmlFor="h-hook" hint="Starts tasks from issues. Leave empty for no webhook.">
          <Input id="h-hook" value={hookEnv} onChange={(e) => setHookEnv(e.target.value)} className="font-mono" />
        </Field>
      </div>
      <div className="sm:col-span-3">
        <Field
          label="API address (optional)"
          htmlFor="h-api"
          hint="Only when the API isn't at the usual place: api.github.com, <host>/api/v3 for GitHub Enterprise, <host>/api/v4 for GitLab."
        >
          <Input id="h-api" value={apiURL} onChange={(e) => setAPIURL(e.target.value)} placeholder="https://…" className="font-mono" />
        </Field>
      </div>
      <p className="text-xs text-muted-foreground sm:col-span-5">
        To open pull requests the token needs write access: on GitHub contents and pull requests (read and write; also Actions, read, to fix failing CI), on GitLab the
        api and write_repository scopes.
      </p>
    </form>
  );
}

function AddRepo({ hosts, onAdd }: { hosts: Host[]; onAdd: (body: Record<string, string>) => Promise<boolean> }) {
  const [hostID, setHostID] = useState(hosts[0].id);
  const [path, setPath] = useState("");
  const [branch, setBranch] = useState("main");
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (await onAdd({ host_id: hostID, path: path.trim(), default_branch: branch.trim() })) setPath("");
  }
  return (
    <form onSubmit={submit} className="grid gap-3 rounded-md border p-3 sm:grid-cols-[1fr_2fr_1fr_auto] sm:items-end">
      <Field label="Host" htmlFor="r-host">
        <Select id="r-host" value={hostID} onChange={(e) => setHostID(e.target.value)}>
          {hosts.map((h) => (
            <option key={h.id} value={h.id}>
              {h.name}
            </option>
          ))}
        </Select>
      </Field>
      <Field label="Repository" htmlFor="r-path">
        <Input id="r-path" value={path} onChange={(e) => setPath(e.target.value)} placeholder="owner/name" required className="font-mono" />
      </Field>
      <Field label="Default branch" htmlFor="r-branch">
        <Input id="r-branch" value={branch} onChange={(e) => setBranch(e.target.value)} required className="font-mono" />
      </Field>
      <Button type="submit">Allow</Button>
    </form>
  );
}
