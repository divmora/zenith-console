import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Lock } from "lucide-react";
import { get, put } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";
import { tokens, usd } from "@/format";
import type { UsageReport } from "@/types";

const PERIODS = [
  { days: 1, label: "Today" },
  { days: 7, label: "7 days" },
  { days: 30, label: "30 days" },
];

export default function UsagePage() {
  const me = useMe();
  const [days, setDays] = useState(30);
  const [data, setData] = useState<UsageReport | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    get<UsageReport>("/api/v1/usage?days=" + days)
      .then(setData)
      .catch((e) => setError(e.message));
  }, [days]);
  useEffect(load, [load]);
  if (!data) return <ErrorNote error={error} />;
  const total = data.repos.reduce((a, r) => ({ tasks: a.tasks + r.tasks, tok: a.tok + r.input_tokens + r.output_tokens, cost: a.cost + r.cost_usd }), {
    tasks: 0,
    tok: 0,
    cost: 0,
  });
  return (
    <>
      <PageHeader
        title="Usage"
        description="Tokens and cost of finished tasks, as zenith counted them. Cost uses each model's prices on the Models page."
        actions={
          <div className="flex rounded-md border p-0.5">
            {PERIODS.map((p) => (
              <button
                key={p.days}
                type="button"
                onClick={() => setDays(p.days)}
                className={cn("rounded px-3 py-1 text-sm", days === p.days ? "bg-accent font-medium" : "text-muted-foreground hover:text-foreground")}
              >
                {p.label}
              </button>
            ))}
          </div>
        }
      />
      <ErrorNote error={error} />
      <div className="mb-6 grid gap-4 sm:grid-cols-3">
        <Stat label="Tasks" value={String(total.tasks)} />
        <Stat label="Tokens" value={tokens(total.tok)} />
        <Stat label="Cost" value={usd(total.cost)} />
      </div>
      <Card className="mb-6">
        <CardContent>
          {data.repos.length === 0 ? (
            <Empty>No finished tasks in this period.</Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Repository</TableHead>
                  <TableHead className="text-right">Tasks</TableHead>
                  <TableHead className="text-right">Input</TableHead>
                  <TableHead className="text-right">Output</TableHead>
                  <TableHead className="text-right">Cost</TableHead>
                  <TableHead className="text-right">Of which reviews</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.repos.map((r) => (
                  <TableRow key={r.repo_path}>
                    <TableCell className="font-mono text-xs">{r.repo_path}</TableCell>
                    <TableCell className="text-right">{r.tasks}</TableCell>
                    <TableCell className="text-right">{tokens(r.input_tokens)}</TableCell>
                    <TableCell className="text-right">{tokens(r.output_tokens)}</TableCell>
                    <TableCell className="text-right">{usd(r.cost_usd)}</TableCell>
                    <TableCell className="text-right text-muted-foreground">
                      {r.review_tokens > 0 ? tokens(r.review_tokens) + " tokens" + (r.review_cost_usd > 0 ? ", " + usd(r.review_cost_usd) : "") : "none"}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
      <BudgetsCard data={data} admin={me.role === "admin"} onSaved={load} />
    </>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border bg-card px-4 py-3">
      <p className="text-xs text-muted-foreground">{label}</p>
      <p className="text-2xl font-semibold tabular-nums">{value}</p>
    </div>
  );
}

function Meter({ used, budget }: { used: number; budget: number }) {
  const pct = Math.min(100, Math.round((used / budget) * 100));
  return (
    <div className="h-2 overflow-hidden rounded-full bg-muted" role="meter" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
      <div className={cn("h-full", pct >= 100 ? "bg-destructive" : pct >= 80 ? "bg-warning" : "bg-primary", widthClass(pct))} />
    </div>
  );
}

// widthClass picks a width class (no inline styles: the CSP allows none).
function widthClass(pct: number): string {
  const steps = ["w-0", "w-1/12", "w-2/12", "w-3/12", "w-4/12", "w-5/12", "w-6/12", "w-7/12", "w-8/12", "w-9/12", "w-10/12", "w-11/12", "w-full"];
  return steps[Math.round((pct / 100) * 12)];
}

function BudgetsCard({ data, admin, onSaved }: { data: UsageReport; admin: boolean; onSaved: () => void }) {
  const b = data.budgets;
  const [daily, setDaily] = useState(String(b.daily_token_budget || ""));
  const [repoDaily, setRepoDaily] = useState(String(b.repo_daily_token_budget || ""));
  const [error, setError] = useState("");
  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    try {
      await put("/api/v1/budgets", { daily_token_budget: Number(daily) || 0, repo_daily_token_budget: Number(repoDaily) || 0 });
      onSaved();
    } catch (err) {
      setError((err as Error).message);
    }
  }
  const topRepo = b.today_by_repo[0];
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          Daily token budgets {!b.licensed && <Lock className="size-4 text-muted-foreground" />}
        </CardTitle>
        <CardDescription>
          A task that would start over a budget doesn't start, and a running task stops at what is left (UTC days). A quarter of what is left, at most 500k
          tokens, is kept for the review of the change.
          {!b.licensed && " Budgets need a Divmora licence with the budgets feature."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <ErrorNote error={error} />
        {b.licensed && b.daily_token_budget > 0 && (
          <div className="space-y-1">
            <p>
              All repositories: {tokens(b.used_today)} of {tokens(b.daily_token_budget)} today
            </p>
            <Meter used={b.used_today} budget={b.daily_token_budget} />
          </div>
        )}
        {b.licensed && b.repo_daily_token_budget > 0 && topRepo && (
          <div className="space-y-1">
            <p>
              Busiest repository, <code>{topRepo.repo_path}</code>: {tokens(topRepo.input_tokens + topRepo.output_tokens)} of {tokens(b.repo_daily_token_budget)} today
            </p>
            <Meter used={topRepo.input_tokens + topRepo.output_tokens} budget={b.repo_daily_token_budget} />
          </div>
        )}
        {admin && b.licensed && (
          <form onSubmit={submit} className="grid gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end">
            <Field label="All repositories, tokens per day" htmlFor="b-all" hint="0 or empty: no budget.">
              <Input id="b-all" type="number" min="0" value={daily} onChange={(e) => setDaily(e.target.value)} />
            </Field>
            <Field label="Each repository, tokens per day" htmlFor="b-repo" hint="0 or empty: no budget.">
              <Input id="b-repo" type="number" min="0" value={repoDaily} onChange={(e) => setRepoDaily(e.target.value)} />
            </Field>
            <Button type="submit">Save budgets</Button>
          </form>
        )}
      </CardContent>
    </Card>
  );
}
