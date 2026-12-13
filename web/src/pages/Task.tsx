import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link, useParams } from "react-router-dom";
import {
  AlertTriangle,
  ArrowLeft,
  Bot,
  CheckCircle2,
  FileCode2,
  GitBranch,
  GitCommit,
  Minimize2,
  ShieldAlert,
  Terminal,
  XCircle,
} from "lucide-react";
import { get, getText, post } from "@/api";
import { useMe } from "@/App";
import { ErrorNote, StatusBadge } from "@/components/common";
import { DiffView } from "@/components/DiffView";
import { Prose } from "@/components/Prose";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { duration, shortSHA, tokens, when } from "@/format";
import type { Check, Result, Task, ZenithEvent } from "@/types";
import { taskTitle } from "./Tasks";

const finishedStatuses = new Set(["done", "failed", "budget_exceeded", "awaiting_approval", "usage_error", "cancelled", "error"]);

export default function TaskPage() {
  const { id = "" } = useParams();
  const me = useMe();
  const [task, setTask] = useState<Task | null>(null);
  const [events, setEvents] = useState<ZenithEvent[]>([]);
  const [error, setError] = useState("");
  const [tab, setTabState] = useState<"activity" | "changes">(location.hash === "#changes" ? "changes" : "activity");
  // The tab is in the URL (#changes), so it can be linked to.
  const setTab = (t: "activity" | "changes") => {
    setTabState(t);
    history.replaceState(null, "", t === "changes" ? "#changes" : location.pathname + location.search);
  };
  const [cancelling, setCancelling] = useState(false);

  useEffect(() => {
    setEvents([]);
    get<Task>("/api/v1/tasks/" + id)
      .then(setTask)
      .catch((e) => setError(e.message));
    // The stream replays stored events, follows new ones, and reconnects
    // on its own (sending Last-Event-ID) after a dropped connection.
    const es = new EventSource(`/api/v1/tasks/${id}/events`);
    es.onmessage = (m) => {
      const ev = JSON.parse(m.data) as ZenithEvent;
      setEvents((prev) => (prev.length > 0 && prev[prev.length - 1].seq >= ev.seq ? prev : [...prev, ev]));
    };
    es.addEventListener("task", (m) => {
      const t = JSON.parse((m as MessageEvent).data) as Task;
      setTask((prev) => ({ ...(prev ?? t), ...t, result: prev?.result }));
    });
    es.addEventListener("end", () => {
      es.close();
      get<Task>("/api/v1/tasks/" + id)
        .then(setTask)
        .catch((e) => setError(e.message));
    });
    return () => es.close();
  }, [id]);

  const usage = useMemo(() => {
    for (let i = events.length - 1; i >= 0; i--) if (events[i].usage) return events[i].usage;
    return task?.result?.usage;
  }, [events, task]);

  if (!task) return <ErrorNote error={error} />;
  const running = !finishedStatuses.has(task.status);
  const canCancel = running && !task.cancel_requested && (task.created_by === me.email || me.role === "admin");

  async function cancel() {
    if (!confirm("Stop this task? The agent's work so far is discarded.")) return;
    setCancelling(true);
    try {
      setTask({ ...task!, ...(await post<Task>(`/api/v1/tasks/${id}/cancel`)) });
    } catch (e) {
      setError((e as Error).message);
    }
    setCancelling(false);
  }

  return (
    <>
      <Link to="/" className="mb-4 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" /> Tasks
      </Link>
      <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0 flex-1">
          <div className="mb-2 flex flex-wrap items-center gap-2">
            <StatusBadge status={task.status} />
            {task.cancel_requested && running && <span className="text-xs text-muted-foreground">stopping…</span>}
            {task.persona && <span className="rounded-full border px-2 py-0.5 text-xs">{task.persona}</span>}
          </div>
          <h1 className="text-xl font-semibold tracking-tight break-words">{taskTitle(task)}</h1>
          <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
            <span className="font-mono">
              {task.repo_path}@{task.base_branch}
            </span>
            {task.branch && (
              <span className="inline-flex items-center gap-1 font-mono">
                <GitBranch className="size-3.5" /> {task.branch}
              </span>
            )}
            <span>by {task.created_by}</span>
            <span title={when(task.created_at)}>
              {task.started_at ? "ran " + duration(task.started_at, task.finished_at) : running ? "waiting to start" : "never started"}
            </span>
            {task.status === "cancelled" && task.cancelled_by && <span>stopped by {task.cancelled_by}</span>}
            {usage && (
              <span title={`${usage.input_tokens} in, ${usage.output_tokens} out`}>
                {tokens(usage.input_tokens + usage.output_tokens)} tokens, {usage.model_calls} model calls
              </span>
            )}
          </p>
        </div>
        {canCancel && (
          <Button variant="outline" onClick={cancel} disabled={cancelling}>
            Stop task
          </Button>
        )}
      </div>
      <ErrorNote error={error} />
      {task.error && !task.result && <ErrorNote error={task.error} />}
      {task.result && <ResultCard result={task.result} />}
      {task.task && task.task.includes("\n") && (
        <details className="mb-6 rounded-lg border bg-card px-4 py-3 text-sm">
          <summary className="cursor-pointer font-medium">Full task</summary>
          <p className="mt-2 whitespace-pre-wrap text-muted-foreground">{task.task}</p>
        </details>
      )}
      <div className="mb-4 flex gap-1 border-b">
        <TabButton active={tab === "activity"} onClick={() => setTab("activity")}>
          Activity
        </TabButton>
        <TabButton active={tab === "changes"} onClick={() => setTab("changes")} disabled={!task.has_diff}>
          Changes{task.result?.files ? ` (${task.result.files.length})` : ""}
        </TabButton>
      </div>
      {tab === "activity" ? <Timeline events={events} running={running} /> : <Changes task={task} />}
    </>
  );
}

function TabButton({ active, children, ...props }: { active: boolean; children: ReactNode } & React.ComponentProps<"button">) {
  return (
    <button
      {...props}
      className={cn(
        "-mb-px border-b-2 px-3 py-2 text-sm font-medium disabled:opacity-40",
        active ? "border-primary text-foreground" : "border-transparent text-muted-foreground hover:text-foreground",
      )}
    >
      {children}
    </button>
  );
}

function ResultCard({ result }: { result: Result }) {
  const finalChecks = (result.checks ?? []).filter((c) => c.stage !== "baseline");
  return (
    <Card className="mb-6">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          Result
          <Verified result={result} />
          {result.commit_sha && (
            <span className="inline-flex items-center gap-1 font-mono text-xs font-normal text-muted-foreground">
              <GitCommit className="size-3.5" /> {shortSHA(result.commit_sha)}
            </span>
          )}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        {result.summary && <Prose text={result.summary} />}
        {!result.summary && result.error && <p className="whitespace-pre-wrap text-destructive">{result.error}</p>}
        {result.plan && (
          <details>
            <summary className="cursor-pointer font-medium">Plan</summary>
            <Prose text={result.plan} className="mt-2 text-muted-foreground" />
          </details>
        )}
        {(result.warnings?.length ?? 0) > 0 && (
          <ul className="space-y-1">
            {result.warnings!.map((w, i) => (
              <li key={i} className="flex items-start gap-2 text-warning">
                <AlertTriangle className="mt-0.5 size-4 shrink-0" /> <span className="text-foreground">{w}</span>
              </li>
            ))}
          </ul>
        )}
        {(result.secret_findings?.length ?? 0) > 0 && (
          <div className="flex items-start gap-2 rounded-md bg-danger-soft px-3 py-2 text-destructive">
            <ShieldAlert className="mt-0.5 size-4 shrink-0" />
            <span>
              Lines that look like credentials:{" "}
              {result.secret_findings!.map((f) => (
                <code key={f.path + f.line} className="mr-1">
                  {f.path}:{f.line}
                </code>
              ))}
            </span>
          </div>
        )}
        {finalChecks.length > 0 && <Checks checks={finalChecks} />}
      </CardContent>
    </Card>
  );
}

function Verified({ result }: { result: Result }) {
  if (result.verified === true)
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-success-soft px-2 py-0.5 text-xs font-medium text-success">
        <CheckCircle2 className="size-3.5" /> Verified
      </span>
    );
  if (result.verified === false)
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-warning-soft px-2 py-0.5 text-xs font-medium text-warning">
        <AlertTriangle className="size-3.5" /> Not verified
      </span>
    );
  return <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-normal text-muted-foreground">No checks found</span>;
}

function Checks({ checks }: { checks: Check[] }) {
  return (
    <ul className="divide-y rounded-md border">
      {checks.map((c, i) => (
        <li key={i} className="px-3 py-2">
          <CheckLine check={c} />
        </li>
      ))}
    </ul>
  );
}

function CheckLine({ check: c }: { check: Check }) {
  const icon = c.passed ? (
    <CheckCircle2 className="size-4 text-success" />
  ) : c.unavailable || c.pre_existing ? (
    <AlertTriangle className="size-4 text-warning" />
  ) : (
    <XCircle className="size-4 text-destructive" />
  );
  const note = c.unavailable ? "could not run" : c.pre_existing ? "already failed before the change" : c.passed ? "" : `exit ${c.exit_code}`;
  return (
    <details>
      <summary className="flex cursor-pointer items-center gap-2 text-sm">
        {icon}
        <code>{c.command}</code>
        <span className="text-xs text-muted-foreground">
          {c.stage}
          {c.round ? ` round ${c.round}` : ""}
          {note && ` · ${note}`}
          {c.duration_ms ? ` · ${(c.duration_ms / 1000).toFixed(1)}s` : ""}
        </span>
      </summary>
      {c.output && <pre className="mt-2 max-h-80 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">{c.output}</pre>}
    </details>
  );
}

// ---- activity ----

function Timeline({ events, running }: { events: ZenithEvent[]; running: boolean }) {
  const results = useMemo(() => {
    const m = new Map<string, ZenithEvent>();
    for (const e of events) if (e.type === "tool_result" && e.tool) m.set(e.tool.id, e);
    return m;
  }, [events]);
  const endRef = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  useEffect(() => {
    const onScroll = () => {
      follow.current = window.innerHeight + window.scrollY >= document.body.scrollHeight - 120;
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);
  useEffect(() => {
    if (running && follow.current) endRef.current?.scrollIntoView({ block: "end" });
  }, [events.length, running]);

  if (events.length === 0) {
    return <p className="text-sm text-muted-foreground">{running ? "Waiting for the sandbox to start…" : "No activity was recorded."}</p>;
  }
  return (
    <ol className="space-y-2">
      {events.map((e) => (
        <EventItem key={e.seq} event={e} result={e.tool ? results.get(e.tool.id) : undefined} />
      ))}
      {running && <li className="pl-7 text-sm text-muted-foreground">Working…</li>}
      <div ref={endRef} />
    </ol>
  );
}

function Row({ icon, children, className }: { icon: ReactNode; children: ReactNode; className?: string }) {
  return (
    <li className={cn("flex gap-3 text-sm", className)}>
      <span className="mt-0.5 shrink-0 text-muted-foreground">{icon}</span>
      <div className="min-w-0 flex-1">{children}</div>
    </li>
  );
}

function EventItem({ event: e, result }: { event: ZenithEvent; result?: ZenithEvent }) {
  switch (e.type) {
    case "task_started":
      return (
        <Row icon={<Bot className="size-4" />}>
          <span className="text-muted-foreground">Started{e.model ? ` with ${e.model}` : ""}.</span>
        </Row>
      );
    case "assistant_text":
      return e.text ? (
        <Row icon={<Bot className="size-4" />}>
          <Prose text={e.text} />
        </Row>
      ) : null;
    case "tool_call":
      return <ToolCall event={e} result={result} />;
    case "check":
      return e.check ? (
        <Row icon={<Terminal className="size-4" />}>
          <CheckLine check={e.check} />
        </Row>
      ) : null;
    case "warning":
      return (
        <Row icon={<AlertTriangle className="size-4 text-warning" />}>
          <span>{e.text}</span>
        </Row>
      );
    case "committed":
      return (
        <Row icon={<GitCommit className="size-4" />}>
          <span>
            Committed <code>{shortSHA(e.commit?.sha)}</code>
            {e.commit?.branch && (
              <>
                {" "}
                on <code>{e.commit.branch}</code>
              </>
            )}
            {e.commit?.files && ` (${e.commit.files.length} file${e.commit.files.length === 1 ? "" : "s"})`}
          </span>
        </Row>
      );
    case "compacted":
      return (
        <Row icon={<Minimize2 className="size-4" />}>
          <span className="text-muted-foreground">{e.text || "The conversation was shortened."}</span>
        </Row>
      );
    case "plan_proposed":
      return (
        <Row icon={<FileCode2 className="size-4" />}>
          <p className="font-medium">Proposed plan</p>
          <Prose text={e.text ?? ""} className="mt-1 text-muted-foreground" />
        </Row>
      );
    case "resumed":
      return (
        <Row icon={<Bot className="size-4" />}>
          <span className="text-muted-foreground">{e.text}</span>
        </Row>
      );
    case "task_finished":
      return (
        <Row icon={<CheckCircle2 className="size-4" />}>
          <span className="text-muted-foreground">Finished: {e.result?.status ?? "unknown"}.</span>
        </Row>
      );
    default:
      // model_call, usage and tool_result (shown with its call) need no row.
      return null;
  }
}

function toolSummary(name: string, input: unknown): string {
  const i = (input ?? {}) as Record<string, unknown>;
  const pick = (k: string) => (typeof i[k] === "string" ? (i[k] as string) : "");
  switch (name) {
    case "run_command":
      return pick("command");
    case "read_file":
    case "write_file":
    case "edit_file":
    case "list_files":
      return pick("path") || ".";
    case "grep":
      return pick("pattern") + (pick("path") ? " in " + pick("path") : "");
    case "finish":
      return "";
    default:
      return "";
  }
}

function ToolCall({ event: e, result }: { event: ZenithEvent; result?: ZenithEvent }) {
  const t = e.tool!;
  if (t.name === "finish") return null; // the summary shows in the result
  const summary = toolSummary(t.name, t.input);
  const out = result?.tool;
  return (
    <Row icon={<Terminal className={cn("size-4", out?.is_error && "text-destructive")} />}>
      <details>
        <summary className="cursor-pointer">
          <span className="font-medium">{t.name}</span> {summary && <code className="break-all">{summary}</code>}
          {out?.is_error && <span className="ml-2 text-xs text-destructive">error</span>}
          {out?.duration_ms ? <span className="ml-2 text-xs text-muted-foreground">{(out.duration_ms / 1000).toFixed(1)}s</span> : null}
        </summary>
        {t.name !== "run_command" && t.input != null && (
          <pre className="mt-2 max-h-60 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">{JSON.stringify(t.input, null, 2)}</pre>
        )}
        {out?.output && <pre className="mt-2 max-h-80 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">{out.output}</pre>}
      </details>
    </Row>
  );
}

// ---- changes ----

function Changes({ task }: { task: Task }) {
  const [diff, setDiff] = useState<string | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    getText(`/api/v1/tasks/${task.id}/diff`)
      .then(setDiff)
      .catch((e) => setError(e.message));
  }, [task.id]);
  if (error) return <ErrorNote error={error} />;
  if (diff === null) return <p className="text-sm text-muted-foreground">Loading the diff…</p>;
  return (
    <>
      {task.diff_truncated && <ErrorNote error="The diff is too large to show in full; it is cut off." />}
      <DiffView diff={diff} />
    </>
  );
}

