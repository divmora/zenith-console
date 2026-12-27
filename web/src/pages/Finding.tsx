import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ArrowLeft, GitPullRequest, Play, RotateCcw } from "lucide-react";
import { get, post } from "@/api";
import { ErrorNote } from "@/components/common";
import { FindingStatusBadge, SeverityBadge } from "@/components/finding";
import { Prose } from "@/components/Prose";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Textarea } from "@/components/ui/textarea";
import { shortSHA, when } from "@/format";
import { FINDING_CATEGORIES, type Finding, type Task } from "@/types";

export default function FindingPage() {
  const { id = "" } = useParams();
  const [finding, setFinding] = useState<Finding | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(
    () =>
      get<Finding>("/api/v1/findings/" + id)
        .then(setFinding)
        .catch((e) => setError(e.message)),
    [id],
  );
  useEffect(() => {
    load();
    const t = setInterval(load, 10000);
    return () => clearInterval(t);
  }, [load]);

  if (!finding) return <ErrorNote error={error} />;
  const f = finding;
  return (
    <>
      <Link to="/findings" className="mb-4 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="size-4" /> Findings
      </Link>
      <div className="mb-6">
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <FindingStatusBadge status={f.status} />
          <SeverityBadge severity={f.severity} />
          <span className="rounded-full border px-2 py-0.5 text-xs">{FINDING_CATEGORIES.find((c) => c.value === f.category)?.label ?? f.category}</span>
          <span className="text-xs text-muted-foreground">{f.confidence} confidence</span>
        </div>
        <h1 className="text-xl font-semibold tracking-tight break-words">{f.title}</h1>
        <p className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-sm text-muted-foreground">
          <span className="font-mono">
            {f.repo_path}@{f.base_branch}
          </span>
          <span>
            found {when(f.first_seen_at)}
            {f.persona && ` by ${f.persona}`}
          </span>
          {f.scan_task_id && (
            <Link to={"/tasks/" + f.scan_task_id} className="text-primary hover:underline">
              the scan
            </Link>
          )}
        </p>
      </div>
      <ErrorNote error={error} />
      <History finding={f} />
      <Actions finding={f} onChange={(n) => (setFinding(n), setError(""))} onError={(e) => (setError(e), load())} />
      <Card>
        <CardContent className="space-y-5 text-sm">
          <Section title="Problem">
            <Prose text={f.description} />
          </Section>
          <section>
            <h2 className="mb-1.5 font-mono text-xs font-medium break-all">
              {f.path}:{f.start_line}
              {f.end_line > f.start_line && `-${f.end_line}`}
              {f.base_sha && <span className="font-normal text-muted-foreground"> at {shortSHA(f.base_sha)}</span>}
            </h2>
            <pre className="overflow-x-auto rounded-md bg-muted p-3 text-xs">{f.evidence}</pre>
          </section>
          <Section title="Suggested fix">
            <Prose text={f.suggested_fix} />
          </Section>
          <Section title="How to check">
            <Prose text={f.how_to_check} />
          </Section>
        </CardContent>
      </Card>
    </>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-1.5 font-medium">{title}</h2>
      {children}
    </section>
  );
}

// History says who started work on the finding or dismissed it, and what
// came of it.
function History({ finding: f }: { finding: Finding }) {
  if (!f.started_at && !f.dismissed_at && !f.fixed_at) return null;
  const pr = { open: "waiting to be merged", merged: "merged", closed: "closed without being merged" };
  return (
    <ul className="mb-6 space-y-1.5 rounded-lg border bg-card px-4 py-3 text-sm">
      {f.started_at && (
        <li>
          {f.started_by} started work on {when(f.started_at)}
          {f.task_id && (
            <>
              {": "}
              <Link to={"/tasks/" + f.task_id} className="text-primary hover:underline">
                open the task
              </Link>
            </>
          )}
        </li>
      )}
      {f.pr_url && (
        <li className="flex flex-wrap items-center gap-1.5">
          <GitPullRequest className="size-4 text-muted-foreground" aria-hidden />
          <a href={f.pr_url} target="_blank" rel="noreferrer noopener" className="text-primary hover:underline">
            Pull request #{f.pr_number}
          </a>
          {f.pr_state && <span>{pr[f.pr_state]}</span>}
        </li>
      )}
      {f.fixed_at && <li>Fixed on {when(f.fixed_at)}</li>}
      {f.dismissed_at && (
        <li>
          {f.dismissed_by} dismissed it on {when(f.dismissed_at)}: <span className="whitespace-pre-wrap">{f.dismiss_reason}</span>
        </li>
      )}
    </ul>
  );
}

function Actions({ finding: f, onChange, onError }: { finding: Finding; onChange: (f: Finding) => void; onError: (e: string) => void }) {
  const navigate = useNavigate();
  const [note, setNote] = useState("");
  const [plan, setPlan] = useState(true);
  const [dismissing, setDismissing] = useState(false);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  async function act(fn: () => Promise<void>) {
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      onError((e as Error).message);
    }
    setBusy(false);
  }
  const start = () => act(async () => navigate("/tasks/" + (await post<Task>(`/api/v1/findings/${f.id}/start`, { note, approve_plan: plan })).id));
  const dismiss = () =>
    act(async () => {
      onChange(await post<Finding>(`/api/v1/findings/${f.id}/dismiss`, { reason }));
      setDismissing(false);
      setReason("");
    });
  const reopen = () => act(async () => onChange(await post<Finding>(`/api/v1/findings/${f.id}/reopen`)));

  if (dismissing && f.status !== "dismissed" && f.status !== "fixed")
    return (
      <Card className="mb-6">
        <CardContent className="space-y-3">
          <label htmlFor="reason" className="text-sm font-medium">
            Why dismiss it?
          </label>
          <Textarea id="reason" value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={2000} placeholder="Not a problem here: this code only runs in tests." autoFocus />
          <p className="text-xs text-muted-foreground">Later scans won't bring it back.</p>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setDismissing(false)}>
              Cancel
            </Button>
            <Button disabled={busy || !reason.trim()} onClick={dismiss}>
              Dismiss
            </Button>
          </div>
        </CardContent>
      </Card>
    );
  if (f.status === "open")
    return (
      <Card className="mb-6">
        <CardContent className="space-y-3">
          <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} maxLength={2000} aria-label="Note for the agent" placeholder="Optional: anything the agent should know before it fixes this" />
          <div className="flex flex-wrap items-center justify-between gap-3">
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" className="size-4 accent-primary" checked={plan} onChange={(e) => setPlan(e.target.checked)} />
              Review the plan first
            </label>
            <div className="flex gap-2">
              <Button variant="outline" disabled={busy} onClick={() => setDismissing(true)}>
                Dismiss
              </Button>
              <Button disabled={busy} onClick={start}>
                <Play /> Start work
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>
    );
  return (
    <div className="mb-6 flex flex-wrap items-center gap-2">
      <Button variant="outline" disabled={busy} onClick={reopen}>
        <RotateCcw /> Open again
      </Button>
      {f.status === "in_progress" && (
        <>
          <Button variant="outline" disabled={busy} onClick={() => setDismissing(true)}>
            Dismiss
          </Button>
          <span className="text-xs text-muted-foreground">It becomes fixed when its pull request is merged.</span>
        </>
      )}
    </div>
  );
}
