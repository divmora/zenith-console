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
  GitPullRequest,
  Loader2,
  Minimize2,
  ScanSearch,
  ShieldAlert,
  Terminal,
  Wrench,
  XCircle,
} from "lucide-react";
import { get, getText, post } from "@/api";
import { useMe } from "@/App";
import { ErrorNote, StatusBadge } from "@/components/common";
import { SeverityBadge } from "@/components/finding";
import { DiffView } from "@/components/DiffView";
import { Prose } from "@/components/Prose";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { duration, shortSHA, tokens, usd, when } from "@/format";
import type { Check, HandledComment, Result, Review, Setup, Task, ZenithEvent } from "@/types";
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

  // streamKey reopens the event stream after an action that makes the task
  // run again (approve, feedback, publish); lastSeq keeps it from replaying.
  const [streamKey, setStreamKey] = useState(0);
  const lastSeq = useRef(0);
  useEffect(() => {
    setEvents([]);
    lastSeq.current = 0;
  }, [id]);
  useEffect(() => {
    get<Task>("/api/v1/tasks/" + id)
      .then(setTask)
      .catch((e) => setError(e.message));
    // The stream replays stored events, follows new ones, and reconnects
    // on its own (sending Last-Event-ID) after a dropped connection.
    const es = new EventSource(`/api/v1/tasks/${id}/events?after=${lastSeq.current}`);
    es.onmessage = (m) => {
      const ev = JSON.parse(m.data) as ZenithEvent;
      lastSeq.current = Math.max(lastSeq.current, ev.seq);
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
  }, [id, streamKey]);

  const usage = useMemo(() => {
    for (let i = events.length - 1; i >= 0; i--) if (events[i].usage) return events[i].usage;
    return task?.result?.usage;
  }, [events, task]);

  if (!task) return <ErrorNote error={error} />;
  const running = !finishedStatuses.has(task.status);
  const canCancel = running && !task.cancel_requested && (task.created_by === me.email || me.role === "admin");
  const canDecide = task.created_by === me.email || me.role !== "member";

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
            <span>
              by {task.created_by.replace(/^(github|gitlab):/, "@")}
              {task.source === "issue" && task.issue_number ? (
                <>
                  {" "}
                  from{" "}
                  <a href={task.issue_url} target="_blank" rel="noreferrer noopener" className="text-primary hover:underline">
                    issue #{task.issue_number}
                  </a>
                </>
              ) : null}
            </span>
            {task.kind === "revise" && task.pr_url && (
              <a href={task.pr_url} target="_blank" rel="noreferrer noopener" className="text-primary hover:underline">
                pull request #{task.pr_number}
              </a>
            )}
            {task.finding_id && (
              <Link to={"/findings/" + task.finding_id} className="text-primary hover:underline">
                the finding
              </Link>
            )}
            <span title={when(task.created_at)}>
              {task.started_at ? "ran " + duration(task.started_at, task.finished_at) : running ? "waiting to start" : "never started"}
            </span>
            {task.status === "cancelled" && task.cancelled_by && <span>stopped by {task.cancelled_by}</span>}
            {usage && (
              <span title={`${usage.input_tokens} in, ${usage.output_tokens} out${usage.cached_input_tokens ? `, ${usage.cached_input_tokens} from cache` : ""}`}>
                {tokens(usage.input_tokens + usage.output_tokens)} tokens, {usage.model_calls} model calls
                {task.cost_usd > 0 && `, ${usd(task.cost_usd)}`}
              </span>
            )}
            {usage?.review && (
              <span>
                {tokens(usage.review.input_tokens + usage.review.output_tokens)} of them for the review
                {usage.review.currency === "USD" && (usage.review.cost ?? 0) > 0 && `, ${usd(usage.review.cost)}`}
              </span>
            )}
            {task.model && <span>model {task.model}</span>}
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
      {task.status === "awaiting_approval" && task.result?.plan && (
        <PlanCard task={task} canDecide={canDecide} onDone={(t) => (setTask(t), setStreamKey((k) => k + 1))} onError={setError} />
      )}
      {task.resume_action && running && (
        <p className="mb-4 text-sm text-muted-foreground">
          {task.resume_action === "approve" ? "Plan approved" : "Feedback sent"}
          {task.resumed_by && ` by ${task.resumed_by}`}: the agent continues from its plan.
        </p>
      )}
      {task.status === "done" && task.commit_sha && (
        <PublishCard task={task} canDecide={canDecide} privileged={me.role !== "member"} onStarted={(t) => (setTask(t), setStreamKey((k) => k + 1))} />
      )}
      {task.kind === "scan" && !running && <ScanCard task={task} events={events} />}
      {task.result && task.status !== "awaiting_approval" && <ResultCard result={task.result} scan={task.kind === "scan"} />}
      {task.kind === "setup" && task.status === "done" && (
        <div className="mb-6 flex flex-wrap items-center gap-2 rounded-lg border border-success/40 bg-success-soft px-4 py-3 text-sm">
          <CheckCircle2 className="size-4 text-success" aria-hidden /> The environment is ready: tasks on this repository can use it.
        </div>
      )}
      {task.kind === "setup" && task.repo_id && !running && (
        <p className="mb-6 text-sm">
          <Link to={`/repos/${task.repo_id}/environment`} className="text-primary hover:underline">
            Change the environment
          </Link>
        </p>
      )}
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
        {task.kind !== "scan" && task.kind !== "setup" && (
          <TabButton active={tab === "changes"} onClick={() => setTab("changes")} disabled={!task.has_diff}>
            Changes{task.result?.files ? ` (${task.result.files.length})` : ""}
          </TabButton>
        )}
      </div>
      {tab === "activity" ? <Timeline events={events} running={running} test={task.kind === "setup"} /> : <Changes task={task} />}
    </>
  );
}

// ScanCard says how many problems a scan reported and leads to the list.
// The events have them, also for a scan that was stopped.
function ScanCard({ task, events }: { task: Task; events: ZenithEvent[] }) {
  const n = events.filter((e) => e.type === "finding").length;
  return (
    <div className="mb-6 flex flex-wrap items-center gap-2 rounded-lg border bg-card px-4 py-3 text-sm">
      <ScanSearch className="size-4 text-muted-foreground" aria-hidden />
      {n === 0 ? "The scan reported nothing new." : `The scan reported ${n} problem${n === 1 ? "" : "s"}.`}
      {task.repo_id && (
        <Link to={"/findings?repo_id=" + task.repo_id} className="text-primary hover:underline">
          Findings of this repository
        </Link>
      )}
    </div>
  );
}

function PlanCard({ task, canDecide, onDone, onError }: { task: Task; canDecide: boolean; onDone: (t: Task) => void; onError: (e: string) => void }) {
  const [note, setNote] = useState("");
  const [feedback, setFeedback] = useState("");
  const [busy, setBusy] = useState(false);
  async function act(path: string, body: unknown) {
    setBusy(true);
    try {
      onDone(await post<Task>(`/api/v1/tasks/${task.id}/${path}`, body));
      setNote("");
      setFeedback("");
    } catch (e) {
      onError((e as Error).message);
    }
    setBusy(false);
  }
  return (
    <Card className="mb-6 border-warning/40">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <FileCode2 className="size-4 text-warning" /> The agent proposes a plan
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <Prose text={task.result!.plan!} />
        {canDecide ? (
          <div className="grid gap-4 border-t pt-4 md:grid-cols-2">
            <div className="space-y-2">
              <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} placeholder="Optional: small corrections on top of the plan" />
              <Button disabled={busy} onClick={() => act("approve", { note })}>
                <CheckCircle2 /> Approve and implement
              </Button>
            </div>
            <div className="space-y-2">
              <Textarea value={feedback} onChange={(e) => setFeedback(e.target.value)} rows={2} placeholder="What should the plan do differently?" />
              <Button variant="outline" disabled={busy || !feedback.trim()} onClick={() => act("feedback", { feedback })}>
                Ask for a new plan
              </Button>
            </div>
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">Waiting for {task.created_by} or an approver to review it.</p>
        )}
      </CardContent>
    </Card>
  );
}

function PublishCard({ task, canDecide, privileged, onStarted }: { task: Task; canDecide: boolean; privileged: boolean; onStarted: (t: Task) => void }) {
  const [draft, setDraft] = useState(task.result?.verified === false);
  const [title, setTitle] = useState("");
  const [allowSecrets, setAllowSecrets] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const revise = task.kind === "revise";
  const secrets = (task.result?.secret_findings?.length ?? 0) > 0;

  if (task.publish_state === "done" && task.pr_url) {
    return (
      <div className="mb-6 flex flex-wrap items-center gap-2 rounded-lg border border-success/40 bg-success-soft px-4 py-3 text-sm">
        <GitPullRequest className="size-4 text-success" />
        <a href={task.pr_url} target="_blank" rel="noreferrer noopener" className="font-medium text-success hover:underline">
          Pull request #{task.pr_number}
        </a>
        {task.pr_draft && <span className="rounded-full border px-2 py-0.5 text-xs">draft</span>}
        <span className="text-muted-foreground">{revise ? "updated" : "opened"} by {task.published_by?.replace(/^(github|gitlab):/, "@")}</span>
      </div>
    );
  }
  if (task.publish_state === "running") {
    return (
      <div className="mb-6 flex items-center gap-2 rounded-lg border px-4 py-3 text-sm text-muted-foreground">
        <Loader2 className="size-4 animate-spin" /> {revise ? "Pushing the commit to the pull request…" : "Pushing the branch and opening the pull request…"}
      </div>
    );
  }
  if (!canDecide) return null;
  async function publish() {
    setBusy(true);
    setError("");
    try {
      onStarted(await post<Task>(`/api/v1/tasks/${task.id}/publish`, { draft, title: title.trim(), allow_secrets: allowSecrets }));
    } catch (e) {
      setError((e as Error).message);
    }
    setBusy(false);
  }
  return (
    <Card className="mb-6">
      <CardContent className="space-y-3 text-sm">
        {task.publish_state === "failed" && <ErrorNote error={(revise ? "Updating" : "Opening") + " the pull request failed: " + task.publish_error} />}
        <ErrorNote error={error} />
        <div className="flex flex-wrap items-end gap-3">
          {!revise && (
            <>
              <div className="min-w-64 flex-1 space-y-1.5">
                <label htmlFor="pr-title" className="text-sm font-medium">
                  Pull request title
                </label>
                <Input id="pr-title" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Leave empty to use the task" maxLength={250} />
              </div>
              <label className="flex h-9 items-center gap-2">
                <input type="checkbox" className="size-4 accent-primary" checked={draft} onChange={(e) => setDraft(e.target.checked)} />
                Draft
              </label>
            </>
          )}
          <Button onClick={publish} disabled={busy || (secrets && !allowSecrets)}>
            <GitPullRequest /> {revise ? "Update pull request" : "Open pull request"}
          </Button>
        </div>
        {!revise && task.result?.verified === false && <p className="text-xs text-muted-foreground">zenith could not verify this change, so it opens as a draft unless you untick it.</p>}
        {secrets &&
          (privileged ? (
            <label className="flex items-center gap-2 text-destructive">
              <input type="checkbox" className="size-4" checked={allowSecrets} onChange={(e) => setAllowSecrets(e.target.checked)} />
              I checked the lines that look like credentials; publish anyway.
            </label>
          ) : (
            <p className="text-destructive">The commit adds lines that look like credentials: an approver or admin has to check them before it can be published.</p>
          ))}
        <p className="text-xs text-muted-foreground">
          Pushes <code>{task.branch}</code> {revise ? "to its pull request" : <>and opens a pull request against <code>{task.base_branch}</code></>} with the code host's token. The agent is not involved.
        </p>
      </CardContent>
    </Card>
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

const outcomes = { changed: "Changed", not_changed: "Not changed", unanswered: "No answer" };

// ReviewComments lists what the agent did about each review comment.
function ReviewComments({ comments }: { comments: HandledComment[] }) {
  return (
    <div>
      <p className="mb-2 font-medium">Review comments</p>
      <ul className="space-y-2">
        {comments.map((c) => (
          <li key={c.id} className="rounded-md border px-3 py-2">
            <p className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
              <span className={cn("font-medium", c.outcome === "changed" ? "text-success" : c.outcome === "unanswered" ? "text-warning" : "text-foreground")}>
                {outcomes[c.outcome] ?? c.outcome}
              </span>
              {c.author && <span>for {c.author}</span>}
              {c.path && (
                <code>
                  {c.path}
                  {c.line ? ":" + c.line : ""}
                </code>
              )}
            </p>
            {c.note && <Prose text={c.note} className="mt-1" />}
          </li>
        ))}
      </ul>
    </div>
  );
}

const remarkKinds: Record<string, string> = {
  bug: "Bug",
  behaviour_change: "Unasked change",
  unsupported_claim: "Unsupported claim",
  check_gap: "Gap in the checks",
  other: "Other",
};

// reviewOutcome says in a few words how the review of a change ended.
function reviewOutcome(r: Review): string {
  if (r.status === "incomplete") return "not completed";
  const n = r.remarks?.length ?? 0;
  if (n === 0) return "no remarks";
  const open = r.remarks!.filter((m) => !m.resolved).length;
  return `${n} remark${n === 1 ? "" : "s"}, ${open === 0 ? "all resolved" : open + " open"}`;
}

// ChangeReview shows zenith's own review of the change, open remarks first.
function ChangeReview({ review: r }: { review: Review }) {
  const remarks = [...(r.remarks ?? [])].sort((a, b) => Number(a.resolved) - Number(b.resolved));
  return (
    <div>
      <p className="mb-2 flex flex-wrap items-baseline gap-x-2">
        <span className="font-medium">Zenith's review: {reviewOutcome(r)}</span>
        <span className="text-xs text-muted-foreground">
          by {r.model}, {r.rounds} round{r.rounds === 1 ? "" : "s"}
          {r.sent_back ? `, sent back to the agent ${r.sent_back === 1 ? "once" : r.sent_back + " times"}` : ""}
        </span>
      </p>
      {r.status === "incomplete" && <p className="mb-2 text-warning">The final change was not fully reviewed: {r.error || "the review stopped early"}</p>}
      {r.diff_truncated && <p className="mb-2 text-xs text-muted-foreground">The diff was too long to show the reviewer whole; it could still read the files.</p>}
      {remarks.length > 0 && (
        <ul className="space-y-2">
          {remarks.map((m) => (
            <li key={m.id} className="rounded-md border px-3 py-2">
              <details open={!m.resolved}>
                <summary className="cursor-pointer">
                  <span className={cn("mr-2 text-xs font-medium", m.resolved ? "text-success" : "text-warning")}>{m.resolved ? "Resolved" : "Open"}</span>
                  <SeverityBadge severity={m.severity} />
                  <span className="ml-2 font-medium">{m.title}</span>
                </summary>
                <p className="mt-2 text-xs text-muted-foreground">
                  {remarkKinds[m.kind] ?? m.kind}
                  {m.path && (
                    <>
                      {" in "}
                      <code>
                        {m.path}
                        {m.line ? ":" + m.line : ""}
                      </code>
                    </>
                  )}
                </p>
                <Prose text={m.detail} className="mt-1" />
              </details>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function ResultCard({ result, scan }: { result: Result; scan: boolean }) {
  const finalChecks = (result.checks ?? []).filter((c) => c.stage !== "baseline");
  return (
    <Card className="mb-6">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          Result
          {!scan && <Verified result={result} />}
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
        {result.review && <ChangeReview review={result.review} />}
        {(result.comments?.length ?? 0) > 0 && <ReviewComments comments={result.comments!} />}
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

function Timeline({ events, running, test }: { events: ZenithEvent[]; running: boolean; test: boolean }) {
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
  const item = (e: ZenithEvent) => <EventItem key={e.seq} event={e} test={test} result={e.tool ? results.get(e.tool.id) : undefined} />;
  // What the reviewer did is set apart from the agent's work.
  const groups: { review: boolean; events: ZenithEvent[] }[] = [];
  events.forEach((e, i) => {
    // The setup script's outcome takes the place of "running".
    if (e.setup?.state === "running" && events[i + 1]) return;
    const review = e.phase === "review";
    if (groups.length === 0 || groups[groups.length - 1].review !== review) groups.push({ review, events: [] });
    groups[groups.length - 1].events.push(e);
  });
  return (
    <ol className="space-y-2">
      {groups.map((g) =>
        g.review ? (
          <li key={g.events[0].seq} className="rounded-md border border-dashed px-3 py-2">
            <p className="mb-2 text-xs font-medium text-muted-foreground">The reviewer reads the change</p>
            <ol className="space-y-2">{g.events.map(item)}</ol>
          </li>
        ) : (
          g.events.map(item)
        ),
      )}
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

function EventItem({ event: e, result, test }: { event: ZenithEvent; result?: ZenithEvent; test: boolean }) {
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
    case "setup":
      return e.setup ? <SetupItem setup={e.setup} open={test || e.setup.state === "failed"} /> : null;
    case "finding":
      return e.finding ? (
        <Row icon={<ScanSearch className="size-4" />}>
          <span className="font-medium">{e.finding.title}</span>{" "}
          <span className="text-xs text-muted-foreground">
            {e.finding.severity}, <code>{e.finding.path + ":" + e.finding.start_line}</code>
          </span>
        </Row>
      ) : null;
    case "review":
      return e.review ? (
        <Row icon={<ScanSearch className={cn("size-4", e.review.status === "incomplete" && "text-warning")} />}>
          <span className="font-medium">Reviewed the change: {reviewOutcome(e.review)}</span>
          {e.review.error && <span className="text-muted-foreground"> ({e.review.error})</span>}
          {(e.review.remarks?.length ?? 0) > 0 && (
            <ul className="mt-1 list-disc pl-5 text-muted-foreground">
              {e.review.remarks!.map((m) => (
                <li key={m.id}>
                  {m.title} ({m.resolved ? "resolved" : m.severity})
                </li>
              ))}
            </ul>
          )}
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
          <span className="text-muted-foreground">{FINISHED[e.result?.status ?? ""] ?? `Finished: ${e.result?.status ?? "unknown"}.`}</span>
        </Row>
      );
    default:
      // model_call, usage and tool_result (shown with its call) need no row.
      return null;
  }
}

const setupTitles: Record<Setup["state"], string> = {
  running: "Running the setup script…",
  done: "The setup script finished.",
  failed: "The setup script failed.",
  cached: "Using the environment kept from an earlier setup.",
};

// SetupItem shows a run of the repository's setup script, with its output.
function SetupItem({ setup: s, open }: { setup: Setup; open: boolean }) {
  const icon = <Wrench className={cn("size-4", s.state === "failed" && "text-destructive")} />;
  const title = (
    <>
      <span className={cn(s.state === "failed" ? "text-destructive" : "text-muted-foreground")}>{setupTitles[s.state]}</span>
      {s.state !== "running" && s.duration_ms ? <span className="ml-2 text-xs text-muted-foreground">{(s.duration_ms / 1000).toFixed(1)}s</span> : null}
    </>
  );
  return (
    <Row icon={icon}>
      {s.output ? (
        <details open={open}>
          <summary className="cursor-pointer">{title}</summary>
          {s.truncated && <p className="mt-2 text-xs text-muted-foreground">Only the end of the output was kept.</p>}
          <pre className="mt-2 max-h-96 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">{s.output}</pre>
        </details>
      ) : (
        title
      )}
      {(s.reverted?.length ?? 0) > 0 && (
        <p className="mt-1 text-xs text-muted-foreground">
          The script changed files that git tracks. They were put back, so the change isn't in the agent's commit:{" "}
          <code className="break-all">{s.reverted!.join(", ")}</code>
        </p>
      )}
    </Row>
  );
}

const FINISHED: Record<string, string> = {
  done: "Finished.",
  failed: "Stopped: the agent could not complete the task.",
  budget_exceeded: "Stopped: a step, token or time limit was reached.",
  awaiting_approval: "Stopped for plan review.",
  usage_error: "Stopped: zenith could not start the task.",
};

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
  if (t.name === "finish" || t.name === "finish_scan") return null; // the summary shows in the result
  if (t.name === "submit_review" && !result?.tool?.is_error) return null; // the review has its own row
  if (t.name === "report_finding" && !result?.tool?.is_error) return null; // the finding has its own row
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

