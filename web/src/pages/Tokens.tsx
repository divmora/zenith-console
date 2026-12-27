import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Check, Copy, Trash2 } from "lucide-react";
import { del, get, post } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ago, when } from "@/format";
import type { APIToken, NewAPIToken, Repo } from "@/types";

const SCOPES = [
  { name: "read", title: "Read", hint: "Repositories, models, tasks with their results and diffs, findings" },
  { name: "tasks:create", title: "Create tasks", hint: "Also scans, work on findings, and cancelling" },
  { name: "tasks:approve", title: "Approve plans", hint: "Or ask for a new one" },
  { name: "tasks:publish", title: "Publish", hint: "Open the pull request" },
];

const DAYS = [7, 30, 90, 180, 365];

export default function TokensPage() {
  const admin = useMe().role === "admin";
  const [list, setList] = useState<APIToken[] | null>(null);
  const [repos, setRepos] = useState<Repo[]>([]);
  const [error, setError] = useState("");
  const [made, setMade] = useState<NewAPIToken | null>(null);
  const load = useCallback(() => {
    Promise.all([get<APIToken[]>("/api/v1/tokens"), get<Repo[]>("/api/v1/repos")])
      .then(([t, r]) => {
        setList(t);
        setRepos(r);
      })
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function revoke(t: APIToken) {
    if (!confirm(t.expired ? `Remove ${t.name}?` : `Revoke ${t.name}? Scripts that use it stop working at once.`)) return;
    setError("");
    try {
      await del("/api/v1/tokens/" + t.id);
      if (made?.id === t.id) setMade(null);
      load();
    } catch (e) {
      setError((e as Error).message);
    }
  }
  if (!list) return <ErrorNote error={error} />;
  const path = (id: string) => repos.find((r) => r.id === id)?.path ?? "a removed repository";
  return (
    <>
      <PageHeader
        title="API tokens"
        description={
          <>
            For scripts and CI. Send one as <code>Authorization: Bearer …</code> to <code>/api/v1</code>.
          </>
        }
      />
      <ErrorNote error={error} />
      {made && <Made token={made} onClose={() => setMade(null)} />}
      <Card className="mb-6">
        <CardContent>
          {list.length === 0 ? (
            <Empty>No tokens yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Acts as</TableHead>
                  <TableHead>May</TableHead>
                  <TableHead>Repositories</TableHead>
                  <TableHead>Last used</TableHead>
                  <TableHead>Expires</TableHead>
                  <TableHead className="w-10" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((t) => (
                  <TableRow key={t.id}>
                    <TableCell className="font-medium">{t.name}</TableCell>
                    <TableCell className="text-xs">
                      {t.service ? (
                        <>
                          <code>service:{t.name}</code>
                          <span className="block text-muted-foreground">made by {t.created_by}</span>
                        </>
                      ) : t.mine ? (
                        "you"
                      ) : (
                        t.email
                      )}
                    </TableCell>
                    <TableCell className="text-xs">
                      {SCOPES.filter((s) => t.scopes.includes(s.name)).map((s) => (
                        <span key={s.name} className="block">
                          {s.title}
                        </span>
                      ))}
                    </TableCell>
                    <TableCell className="text-xs">
                      {t.repo_ids.length === 0
                        ? "All"
                        : t.repo_ids.map((id) => (
                            <span key={id} className="block">
                              {path(id)}
                            </span>
                          ))}
                    </TableCell>
                    <TableCell className="text-xs">{t.last_used_at ? <span title={when(t.last_used_at)}>{ago(t.last_used_at)}</span> : "never"}</TableCell>
                    <TableCell className="text-xs">{t.expired ? <span className="text-destructive">expired</span> : <span title={when(t.expires_at)}>{day(t.expires_at)}</span>}</TableCell>
                    <TableCell className="text-right">
                      <Button variant="ghost" size="icon-sm" title={(t.expired ? "Remove " : "Revoke ") + t.name} aria-label={(t.expired ? "Remove " : "Revoke ") + t.name} onClick={() => revoke(t)}>
                        <Trash2 />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
      <TokenForm
        key={made?.id ?? "new"}
        admin={admin}
        repos={repos}
        onMade={(t) => {
          setMade(t);
          load();
          window.scrollTo({ top: 0 });
        }}
      />
    </>
  );
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { dateStyle: "medium" });

// Made shows a new token, the only time it can be read.
function Made({ token, onClose }: { token: NewAPIToken; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(token.token);
      setCopied(true);
    } catch {
      /* no clipboard over plain http: the field can be selected */
    }
  }
  return (
    <Card className="mb-6 border-primary/40" role="status">
      <CardHeader>
        <CardTitle className="text-base">Copy {token.name} now</CardTitle>
        <CardDescription>It is shown only this once. Keep it like a password, in your CI's secrets for example.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        <Input readOnly aria-label="New token" value={token.token} onFocus={(e) => e.currentTarget.select()} className="min-w-0 flex-1 basis-72 font-mono md:text-xs" />
        <Button type="button" onClick={copy}>
          {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy"}
        </Button>
        <Button type="button" variant="ghost" onClick={onClose}>
          Done
        </Button>
      </CardContent>
    </Card>
  );
}

function TokenForm({ admin, repos, onMade }: { admin: boolean; repos: Repo[]; onMade: (t: NewAPIToken) => void }) {
  const [name, setName] = useState("");
  const [service, setService] = useState(false);
  const [scopes, setScopes] = useState<string[]>(["read"]);
  const [some, setSome] = useState(false);
  const [chosen, setChosen] = useState<string[]>([]);
  const [days, setDays] = useState(90);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const toggle = (l: string[], v: string) => (l.includes(v) ? l.filter((x) => x !== v) : [...l, v]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      onMade(await post<NewAPIToken>("/api/v1/tokens", { name: name.trim(), service, scopes, expires_in_days: days, ...(some && { repo_ids: chosen }) }));
    } catch (err) {
      setError((err as Error).message);
      setBusy(false);
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">New token</CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit} className="space-y-5">
          <div className="grid gap-5 sm:grid-cols-2">
            <Field label="Name" htmlFor="t-name" hint="The audit log shows it with each action.">
              <Input id="t-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="nightly-ci" required />
            </Field>
            <Field label="Expires in" htmlFor="t-days">
              <Select id="t-days" value={days} onChange={(e) => setDays(Number(e.target.value))}>
                {DAYS.map((d) => (
                  <option key={d} value={d}>
                    {d} days
                  </option>
                ))}
              </Select>
            </Field>
          </div>
          {admin && (
            <Field
              label="Acts as"
              htmlFor="t-kind"
              hint={
                service
                  ? "A member of its own: it approves and publishes only the tasks it created, and keeps working when you leave."
                  : "It can do what you can, within the choices below, and stops when you lose access."
              }
            >
              <Select id="t-kind" value={service ? "service" : "me"} onChange={(e) => setService(e.target.value === "service")}>
                <option value="me">Me (personal token)</option>
                <option value="service">Itself (service token)</option>
              </Select>
            </Field>
          )}
          <fieldset className="space-y-2">
            <legend className="mb-1.5 text-sm font-medium">May</legend>
            <div className="grid gap-3 sm:grid-cols-2">
              {SCOPES.map((s) => (
                <label key={s.name} className="flex items-start gap-2 text-sm">
                  <input type="checkbox" className="mt-0.5 size-4 accent-primary" checked={scopes.includes(s.name)} onChange={() => setScopes(toggle(scopes, s.name))} />
                  <span>
                    {s.title}
                    <span className="block text-xs text-muted-foreground">{s.hint}</span>
                  </span>
                </label>
              ))}
            </div>
          </fieldset>
          <Field label="Repositories" htmlFor="t-repos">
            <Select id="t-repos" value={some ? "some" : "all"} onChange={(e) => setSome(e.target.value === "some")}>
              <option value="all">All, also ones added later</option>
              <option value="some">Only these</option>
            </Select>
          </Field>
          {some && (
            <div className="grid max-h-60 gap-2 overflow-y-auto rounded-md border p-3 sm:grid-cols-2">
              {repos.map((r) => (
                <label key={r.id} className="flex items-center gap-2 text-sm">
                  <input type="checkbox" className="size-4 accent-primary" checked={chosen.includes(r.id)} onChange={() => setChosen(toggle(chosen, r.id))} />
                  <span className="truncate">{r.path}</span>
                </label>
              ))}
              {repos.length === 0 && <span className="text-sm text-muted-foreground">No repositories are allowed yet.</span>}
            </div>
          )}
          <ErrorNote error={error} />
          <div className="flex justify-end">
            <Button type="submit" disabled={busy || !name.trim() || scopes.length === 0 || (some && chosen.length === 0)}>
              Create token
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
