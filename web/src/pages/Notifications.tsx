import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { AlertCircle, CheckCircle2, Clock, Pencil, RotateCcw, Send, Trash2, XCircle } from "lucide-react";
import { del, get, post, put } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ago, when } from "@/format";
import type { MyNotifications, Notices, NotificationChannel, NotificationDelivery, Repo } from "@/types";

const EVENTS = [
  { name: "plan_waiting", title: "A plan waits for approval" },
  { name: "task_done", title: "A task finished" },
  { name: "task_failed", title: "A task failed" },
  { name: "task_limit", title: "A task reached its limit" },
];
const eventTitle = (name: string) =>
  EVENTS.find((e) => e.name === name)?.title ?? (name === "new_findings" ? "New findings" : name === "test" ? "Test message" : name);

const SUMMARY = { "": "No", daily: "Every day", weekly: "Every Monday" };

export default function NotificationsPage() {
  const admin = useMe().role === "admin";
  return (
    <>
      <PageHeader title="Notifications" description="Hear about a plan that waits for you or a task that ended without keeping the console open." />
      <Mine />
      {admin && <Channels />}
    </>
  );
}

const toggle = (l: string[], v: string) => (l.includes(v) ? l.filter((x) => x !== v) : [...l, v]);

// NoticesFields are the choices that people and channels share.
function NoticesFields({ id, value, onChange }: { id: string; value: Notices; onChange: (v: Partial<Notices>) => void }) {
  return (
    <>
      <fieldset>
        <legend className="mb-2 text-sm font-medium">Tell when</legend>
        <div className="grid gap-2 sm:grid-cols-2">
          {EVENTS.map((e) => (
            <label key={e.name} className="flex items-center gap-2 text-sm">
              <input type="checkbox" className="size-4 accent-primary" checked={value.events.includes(e.name)} onChange={() => onChange({ events: toggle(value.events, e.name) })} />
              {e.title}
            </label>
          ))}
        </div>
      </fieldset>
      <Field label="Summary of new findings" htmlFor={id + "-summary"} hint="At 08:00 UTC, and only when there are new ones.">
        <div className="sm:max-w-xs">
          <Select id={id + "-summary"} value={value.summary} onChange={(e) => onChange({ summary: e.target.value as Notices["summary"] })}>
            {Object.entries(SUMMARY).map(([v, label]) => (
              <option key={v} value={v}>
                {label}
              </option>
            ))}
          </Select>
        </div>
      </Field>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-0.5 size-4 accent-primary" checked={value.include_title} onChange={(e) => onChange({ include_title: e.target.checked })} />
        <span>
          Include the first line of the task
          <span className="block text-xs text-muted-foreground">Otherwise messages only say which repository it is about, who started it and where to look. They never have code, plans or results.</span>
        </span>
      </label>
    </>
  );
}

// Mine is what the signed-in person gets by email.
function Mine() {
  const [data, setData] = useState<MyNotifications | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    get<MyNotifications>("/api/v1/notifications")
      .then(setData)
      .catch((e) => setError(e.message));
  }, []);
  if (!data) return <ErrorNote error={error} />;
  const change = (v: Partial<MyNotifications>) => {
    setData({ ...data, ...v });
    setNotice("");
  };
  const { events, summary, include_title, all_tasks } = data;
  async function save(test: boolean) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      setData(await put<MyNotifications>("/api/v1/notifications", { events, summary, include_title, all_tasks }));
      if (test) await post("/api/v1/notifications/test");
      setNotice(test ? "Saved. A test email is on its way." : "Saved.");
    } catch (e) {
      setError((e as Error).message);
    }
    setBusy(false);
  }
  return (
    <Card className="mb-6">
      <CardHeader>
        <CardTitle className="text-base">Your email</CardTitle>
        <CardDescription>{data.problem ? data.problem : <>Sent to {data.email}, the address you sign in with. Nothing is sent until you choose something.</>}</CardDescription>
      </CardHeader>
      {!data.problem && (
        <CardContent>
          <form
            className="space-y-5"
            onSubmit={(e) => {
              e.preventDefault();
              save(false);
            }}
          >
            <NoticesFields id="me" value={data} onChange={change} />
            <Field label="About" htmlFor="me-tasks">
              <div className="sm:max-w-xs">
                <Select id="me-tasks" value={all_tasks ? "all" : "mine"} onChange={(e) => change({ all_tasks: e.target.value === "all" })}>
                  <option value="mine">Tasks I started in the console</option>
                  <option value="all">All tasks, also from schedules and issues</option>
                </Select>
              </div>
            </Field>
            <ErrorNote error={error} />
            <div className="flex flex-wrap items-center justify-end gap-3">
              <span role="status" className="text-sm text-muted-foreground">
                {notice}
              </span>
              <Button type="button" variant="outline" disabled={busy} onClick={() => save(true)}>
                <Send /> Save and send a test
              </Button>
              <Button type="submit" disabled={busy}>
                Save
              </Button>
            </div>
          </form>
        </CardContent>
      )}
    </Card>
  );
}

function Channels() {
  const [list, setList] = useState<NotificationChannel[] | null>(null);
  const [repos, setRepos] = useState<Repo[]>([]);
  const [deliveries, setDeliveries] = useState<NotificationDelivery[]>([]);
  const [editing, setEditing] = useState<NotificationChannel | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    Promise.all([get<NotificationChannel[]>("/api/v1/notification-channels"), get<Repo[]>("/api/v1/repos"), get<NotificationDelivery[]>("/api/v1/notification-deliveries")])
      .then(([c, r, d]) => {
        setList(c);
        setRepos(r);
        setDeliveries(d);
      })
      .catch((e) => setError(e.message));
  }, []);
  useEffect(() => {
    load();
    const id = setInterval(load, 5000); // deliveries change on their own
    return () => clearInterval(id);
  }, [load]);

  async function run(fn: () => Promise<unknown>) {
    setError("");
    try {
      await fn();
      load();
    } catch (e) {
      setError((e as Error).message);
    }
  }
  if (!list) return <ErrorNote error={error} />;
  const path = (id: string) => repos.find((r) => r.id === id)?.path ?? "a removed repository";
  return (
    <>
      <Card className="mb-6">
        <CardHeader>
          <CardTitle className="text-base">Channels</CardTitle>
          <CardDescription>
            Slack or compatible chats, and signed webhooks for your own tools. Each is for all repositories or for some. The
            address stays in the console's environment: a channel names the variable that holds it.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <ErrorNote error={error} />
          {list.length === 0 ? (
            <Empty>No channels yet.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Repositories</TableHead>
                  <TableHead>Told when</TableHead>
                  <TableHead className="w-28" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((c) => (
                  <TableRow key={c.id}>
                    <TableCell className="whitespace-normal">
                      <span className="font-medium">{c.name}</span>
                      <span className="block text-xs text-muted-foreground">
                        {c.kind === "slack" ? "Slack" : "Webhook"} · <code>{c.url_env}</code>
                      </span>
                      {c.problem && (
                        <span className="mt-1 flex items-start gap-1 text-xs text-destructive">
                          <AlertCircle className="mt-px size-3.5 shrink-0" aria-hidden /> {c.problem}
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="text-xs">
                      {c.repo_ids.length === 0
                        ? "All"
                        : c.repo_ids.map((id) => (
                            <span key={id} className="block">
                              {path(id)}
                            </span>
                          ))}
                    </TableCell>
                    <TableCell className="text-xs">
                      {c.events.map((e) => (
                        <span key={e} className="block">
                          {eventTitle(e)}
                        </span>
                      ))}
                      {c.summary && <span className="block">New findings, {SUMMARY[c.summary].toLowerCase().replace("monday", "Monday")}</span>}
                      {c.events.length === 0 && !c.summary && <span className="text-muted-foreground">Nothing chosen</span>}
                    </TableCell>
                    <TableCell className="text-right">
                      <Button variant="ghost" size="icon-sm" title={"Send a test to " + c.name} aria-label={"Send a test to " + c.name} onClick={() => run(() => post(`/api/v1/notification-channels/${c.id}/test`))}>
                        <Send />
                      </Button>
                      <Button variant="ghost" size="icon-sm" title={"Edit " + c.name} aria-label={"Edit " + c.name} onClick={() => setEditing(c)}>
                        <Pencil />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        title={"Remove " + c.name}
                        aria-label={"Remove " + c.name}
                        onClick={() => {
                          if (!confirm(`Remove ${c.name}? Its deliveries are removed too.`)) return;
                          if (editing?.id === c.id) setEditing(null);
                          run(() => del("/api/v1/notification-channels/" + c.id));
                        }}
                      >
                        <Trash2 />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          <ChannelForm
            key={editing?.id ?? "new" + list.length}
            channel={editing}
            repos={repos}
            onDone={() => {
              setEditing(null);
              load();
            }}
          />
        </CardContent>
      </Card>
      <Deliveries list={deliveries} onRetry={(d) => run(() => post(`/api/v1/notification-deliveries/${d.id}/retry`))} />
    </>
  );
}

function ChannelForm({ channel, repos, onDone }: { channel: NotificationChannel | null; repos: Repo[]; onDone: () => void }) {
  const [name, setName] = useState(channel?.name ?? "");
  const [kind, setKind] = useState<string>(channel?.kind ?? "slack");
  const [urlEnv, setURLEnv] = useState(channel?.url_env ?? "ZENITH_NOTIFY_SLACK_URL");
  const [secretEnv, setSecretEnv] = useState(channel?.secret_env ?? "ZENITH_NOTIFY_WEBHOOK_SECRET");
  const [some, setSome] = useState((channel?.repo_ids.length ?? 0) > 0);
  const [chosen, setChosen] = useState<string[]>(channel?.repo_ids ?? []);
  const [notices, setNotices] = useState<Notices>(
    channel ? { events: channel.events, summary: channel.summary, include_title: channel.include_title } : { events: ["plan_waiting", "task_failed", "task_limit"], summary: "", include_title: false },
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  function pick(k: string) {
    setKind(k);
    if (!channel && urlEnv === (k === "slack" ? "ZENITH_NOTIFY_WEBHOOK_URL" : "ZENITH_NOTIFY_SLACK_URL")) setURLEnv(k === "slack" ? "ZENITH_NOTIFY_SLACK_URL" : "ZENITH_NOTIFY_WEBHOOK_URL");
  }
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    const body = { name: name.trim(), kind, url_env: urlEnv.trim(), ...(kind === "webhook" && { secret_env: secretEnv.trim() }), ...(some && { repo_ids: chosen }), ...notices };
    try {
      await (channel ? put("/api/v1/notification-channels/" + channel.id, body) : post("/api/v1/notification-channels", body));
      onDone();
    } catch (err) {
      setError((err as Error).message);
      setBusy(false);
    }
  }
  // Removed repositories stay listed, so the channel keeps its limit.
  const listed = [...repos.map((r) => ({ id: r.id, path: r.path })), ...(channel?.repo_ids ?? []).filter((id) => !repos.some((r) => r.id === id)).map((id) => ({ id, path: "a removed repository" }))];
  return (
    <form onSubmit={submit} className="space-y-5 rounded-md border p-4">
      <h3 className="text-sm font-semibold">{channel ? "Edit " + channel.name : "New channel"}</h3>
      <div className="grid gap-5 sm:grid-cols-2">
        <Field label="Name" htmlFor="c-name">
          <Input id="c-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} placeholder="Payments team" required />
        </Field>
        <Field label="Kind" htmlFor="c-kind">
          <Select id="c-kind" value={kind} onChange={(e) => pick(e.target.value)}>
            <option value="slack">Slack or compatible (Mattermost, Rocket.Chat)</option>
            <option value="webhook">Signed webhook</option>
          </Select>
        </Field>
        <Field label="Address variable" htmlFor="c-url" hint={kind === "slack" ? "Holds the chat's incoming webhook URL. Set it in the console's environment first." : "Holds the https:// address to post to. Set it in the console's environment first."}>
          <Input id="c-url" value={urlEnv} onChange={(e) => setURLEnv(e.target.value)} className="font-mono" required />
        </Field>
        {kind === "webhook" && (
          <Field label="Secret variable" htmlFor="c-secret" hint="Holds 16 or more random characters. The receiver checks the signature with it.">
            <Input id="c-secret" value={secretEnv} onChange={(e) => setSecretEnv(e.target.value)} className="font-mono" required />
          </Field>
        )}
      </div>
      <NoticesFields id="c" value={notices} onChange={(v) => setNotices({ ...notices, ...v })} />
      <Field label="Repositories" htmlFor="c-repos">
        <div className="sm:max-w-xs">
          <Select id="c-repos" value={some ? "some" : "all"} onChange={(e) => setSome(e.target.value === "some")}>
            <option value="all">All, also ones added later</option>
            <option value="some">Only these</option>
          </Select>
        </div>
      </Field>
      {some && (
        <div className="grid max-h-60 gap-2 overflow-y-auto rounded-md border p-3 sm:grid-cols-2">
          {listed.map((r) => (
            <label key={r.id} className="flex items-center gap-2 text-sm">
              <input type="checkbox" className="size-4 accent-primary" checked={chosen.includes(r.id)} onChange={() => setChosen(toggle(chosen, r.id))} />
              <span className="truncate">{r.path}</span>
            </label>
          ))}
          {listed.length === 0 && <span className="text-sm text-muted-foreground">No repositories are allowed yet.</span>}
        </div>
      )}
      <ErrorNote error={error} />
      <div className="flex justify-end gap-2">
        {channel && (
          <Button type="button" variant="ghost" onClick={onDone}>
            Cancel
          </Button>
        )}
        <Button type="submit" disabled={busy || !name.trim() || (some && chosen.length === 0)}>
          {channel ? "Save" : "Add channel"}
        </Button>
      </div>
    </form>
  );
}

function Deliveries({ list, onRetry }: { list: NotificationDelivery[]; onRetry: (d: NotificationDelivery) => void }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">Deliveries</CardTitle>
        <CardDescription>The last 50 messages, to channels and people. One that fails is tried six times over about nine hours. Tasks don't wait for it.</CardDescription>
      </CardHeader>
      <CardContent>
        {list.length === 0 ? (
          <Empty>Nothing has been sent in the last 30 days.</Empty>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>To</TableHead>
                <TableHead>About</TableHead>
                <TableHead>State</TableHead>
                <TableHead className="text-right">Created</TableHead>
                <TableHead className="w-10" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((d) => (
                <TableRow key={d.id}>
                  <TableCell className="text-sm">{d.recipient}</TableCell>
                  <TableCell className="text-xs">
                    {d.message.task ? (
                      <>
                        <Link to={"/tasks/" + d.message.task.id} className="text-primary hover:underline">
                          {eventTitle(d.event)}
                        </Link>
                        <span className="block text-muted-foreground">{d.message.task.repo}</span>
                      </>
                    ) : d.message.findings ? (
                      `${eventTitle(d.event)}: ${d.message.findings.total}`
                    ) : (
                      eventTitle(d.event)
                    )}
                  </TableCell>
                  <TableCell className="max-w-md text-xs whitespace-normal">
                    <DeliveryState d={d} />
                  </TableCell>
                  <TableCell className="text-right text-xs">
                    <span title={when(d.created_at)}>{ago(d.created_at)}</span>
                  </TableCell>
                  <TableCell>
                    {d.status === "failed" && (
                      <Button variant="ghost" size="icon-sm" title="Send again" aria-label={`Send again to ${d.recipient}`} onClick={() => onRetry(d)}>
                        <RotateCcw />
                      </Button>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>
    </Card>
  );
}

function DeliveryState({ d }: { d: NotificationDelivery }) {
  const [Icon, color, text] =
    d.status === "sent"
      ? [CheckCircle2, "text-success", "Sent"]
      : d.status === "failed"
        ? [XCircle, "text-destructive", `Failed after ${d.attempts} ${d.attempts === 1 ? "attempt" : "attempts"}`]
        : d.error
          ? [Clock, "text-warning", `Attempt ${d.attempts} failed, next at ${when(d.next_attempt_at)}`]
          : [Clock, "text-muted-foreground", "Sending"];
  return (
    <>
      <span className={"inline-flex items-center gap-1 font-medium " + color}>
        <Icon className="size-3.5" aria-hidden /> {text}
      </span>
      {d.error && <span className="block break-words text-muted-foreground">{d.error}</span>}
    </>
  );
}
