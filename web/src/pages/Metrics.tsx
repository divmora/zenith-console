import { useEffect, useMemo, useState } from "react";
import { CheckCircle2, CircleSlash, FileCode2, GitPullRequest, Lock, XCircle } from "lucide-react";
import { APIError, get } from "@/api";
import { ColumnChart, type Point } from "@/components/ColumnChart";
import { ErrorNote, PageHeader } from "@/components/common";
import { Card, CardContent } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";
import { tokens, usd } from "@/format";
import type { DayStat } from "@/types";

const PERIODS = [7, 30, 90];

// Every day in the period, zero-filled, so gaps read as quiet days.
function fill(stats: DayStat[], since: string, days: number): DayStat[] {
  const by = new Map(stats.map((s) => [s.day.slice(0, 10), s]));
  const start = new Date(since);
  const out: DayStat[] = [];
  for (let i = 0; i < days; i++) {
    const d = new Date(start.getTime() + i * 86400000).toISOString().slice(0, 10);
    out.push(by.get(d) ?? { day: d, tasks: 0, done: 0, failed: 0, cancelled: 0, plans: 0, published: 0, input_tokens: 0, output_tokens: 0, cost_usd: 0, avg_seconds: 0 });
  }
  return out;
}

const dayLabel = (d: string) => new Date(d.slice(0, 10) + "T00:00:00Z").toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
const count = (v: number) => (Number.isInteger(v) ? String(v) : v.toFixed(1));
const minutes = (s: number) => (s < 60 ? `${Math.round(s)}s` : `${(s / 60).toFixed(s < 600 ? 1 : 0)}m`);

export default function MetricsPage() {
  const [days, setDays] = useState(30);
  const [data, setData] = useState<{ since: string; stats: DayStat[] } | null>(null);
  const [locked, setLocked] = useState(false);
  const [error, setError] = useState("");
  const [hovered, setHovered] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  useEffect(() => {
    get<{ since: string; stats: DayStat[] }>("/api/v1/metrics?days=" + days)
      .then(setData)
      .catch((e) => (e instanceof APIError && e.status === 402 ? setLocked(true) : setError(e.message)));
  }, [days]);
  const series = useMemo(() => (data ? fill(data.stats, data.since, days) : []), [data, days]);
  const pts = (f: (d: DayStat) => number): Point[] => series.map((d) => ({ label: dayLabel(d.day), value: f(d) }));
  const total = series.reduce(
    (a, d) => ({ tasks: a.tasks + d.tasks, done: a.done + d.done, failed: a.failed + d.failed, published: a.published + d.published, cost: a.cost + d.cost_usd }),
    { tasks: 0, done: 0, failed: 0, published: 0, cost: 0 },
  );
  const outcomeMax = Math.max(0, ...series.map((d) => Math.max(d.done, d.failed)));
  const shown = hovered !== null ? series[hovered] : null;

  return (
    <>
      <PageHeader
        title="Metrics"
        description="Finished tasks per UTC day. Prometheus can scrape /metrics with the token in ZENITH_CONSOLE_METRICS_TOKEN."
        actions={
          !locked && (
            <div className="flex rounded-md border p-0.5">
              {PERIODS.map((p) => (
                <button
                  key={p}
                  type="button"
                  onClick={() => setDays(p)}
                  className={cn("rounded px-3 py-1 text-sm", days === p ? "bg-accent font-medium" : "text-muted-foreground hover:text-foreground")}
                >
                  {p} days
                </button>
              ))}
            </div>
          )
        }
      />
      <ErrorNote error={error} />
      {locked && (
        <div className="flex items-start gap-2 rounded-md border bg-muted/50 px-3 py-2 text-sm">
          <Lock className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          Metrics and long history need a Divmora licence with the metrics feature. The Usage page shows tokens and cost without it.
        </div>
      )}
      {data && (
        <>
          <div className="mb-4 grid gap-4 sm:grid-cols-4">
            <Tile label="Tasks" value={String(total.tasks)} />
            <Tile label="Finished as done" value={total.done + total.failed ? `${Math.round((total.done / (total.done + total.failed)) * 100)}%` : "–"} />
            <Tile label="Pull requests opened" value={String(total.published)} />
            <Tile label="Model cost" value={usd(total.cost)} />
          </div>
          <div className="mb-3 flex min-h-6 flex-wrap items-center gap-x-4 gap-y-1 text-sm" aria-live="polite">
            {shown ? (
              <>
                <span className="font-medium">{dayLabel(shown.day)}</span>
                <Outcome icon={<CheckCircle2 className="size-4 text-success" />} n={shown.done} label="done" />
                <Outcome icon={<XCircle className="size-4 text-destructive" />} n={shown.failed} label="didn't finish" />
                <Outcome icon={<FileCode2 className="size-4 text-warning" />} n={shown.plans} label="waiting on a plan" />
                <Outcome icon={<CircleSlash className="size-4 text-muted-foreground" />} n={shown.cancelled} label="cancelled" />
                <Outcome icon={<GitPullRequest className="size-4 text-muted-foreground" />} n={shown.published} label="PRs opened" />
                <span className="text-muted-foreground">
                  {tokens(shown.input_tokens + shown.output_tokens)} tokens · {usd(shown.cost_usd)} · {minutes(shown.avg_seconds)} average run
                </span>
              </>
            ) : (
              <span className="text-muted-foreground">Point at a day for its details.</span>
            )}
            <button type="button" className="ml-auto text-xs text-primary hover:underline" onClick={() => setTable(!table)}>
              {table ? "Show charts" : "Show as a table"}
            </button>
          </div>
          {table ? (
            <Card>
              <CardContent>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Day (UTC)</TableHead>
                      <TableHead className="text-right">Done</TableHead>
                      <TableHead className="text-right">Didn't finish</TableHead>
                      <TableHead className="text-right">Plans</TableHead>
                      <TableHead className="text-right">Cancelled</TableHead>
                      <TableHead className="text-right">PRs</TableHead>
                      <TableHead className="text-right">Tokens</TableHead>
                      <TableHead className="text-right">Cost</TableHead>
                      <TableHead className="text-right">Avg run</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {[...series].reverse().map((d) => (
                      <TableRow key={d.day}>
                        <TableCell>{dayLabel(d.day)}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.done}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.failed}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.plans}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.cancelled}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.published}</TableCell>
                        <TableCell className="text-right tabular-nums">{tokens(d.input_tokens + d.output_tokens)}</TableCell>
                        <TableCell className="text-right tabular-nums">{usd(d.cost_usd)}</TableCell>
                        <TableCell className="text-right tabular-nums">{d.avg_seconds ? minutes(d.avg_seconds) : "–"}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </CardContent>
            </Card>
          ) : (
            <div className="grid gap-4 md:grid-cols-2">
              <ColumnChart title="Tasks done" points={pts((d) => d.done)} max={outcomeMax} format={count} hovered={hovered} onHover={setHovered} />
              <ColumnChart title="Tasks that didn't finish" points={pts((d) => d.failed)} max={outcomeMax} format={count} hovered={hovered} onHover={setHovered} />
              <ColumnChart title="Model tokens" points={pts((d) => d.input_tokens + d.output_tokens)} format={tokens} hovered={hovered} onHover={setHovered} />
              <ColumnChart title="Model cost (USD)" points={pts((d) => d.cost_usd)} format={usd} hovered={hovered} onHover={setHovered} />
              <ColumnChart title="Average run time" points={pts((d) => d.avg_seconds)} format={minutes} hovered={hovered} onHover={setHovered} />
            </div>
          )}
        </>
      )}
    </>
  );
}

function Tile({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border bg-card px-4 py-3">
      <p className="text-xs text-muted-foreground">{label}</p>
      <p className="text-2xl font-semibold tabular-nums">{value}</p>
    </div>
  );
}

function Outcome({ icon, n, label }: { icon: React.ReactNode; n: number; label: string }) {
  return (
    <span className="inline-flex items-center gap-1">
      {icon}
      <span className="tabular-nums">{n}</span> {label}
    </span>
  );
}
