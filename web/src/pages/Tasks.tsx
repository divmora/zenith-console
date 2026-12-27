import { useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { GitBranch, GitPullRequest } from "lucide-react";
import { get } from "@/api";
import { Empty, ErrorNote, PageHeader, StatusBadge } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ago, duration, firstLine } from "@/format";
import { PERSONAS, type Task } from "@/types";

const PAGE = 50;

export default function TasksPage() {
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const [error, setError] = useState("");
  const [offset, setOffset] = useState(0);
  const navigate = useNavigate();

  useEffect(() => {
    let stop = false;
    const load = () =>
      get<Task[]>(`/api/v1/tasks?limit=${PAGE}&offset=${offset}`)
        .then((t) => !stop && (setTasks(t), setError("")))
        .catch((e) => !stop && setError(e.message));
    load();
    // Running tasks change state on their own: refresh while the page is open.
    const id = setInterval(load, 5000);
    return () => {
      stop = true;
      clearInterval(id);
    };
  }, [offset]);

  return (
    <>
      <PageHeader title="Tasks" description="Everything the agent was asked to do, newest first." />
      <ErrorNote error={error} />
      {tasks && tasks.length === 0 && offset === 0 && (
        <Empty>
          No tasks yet. <Link to="/tasks/new" className="text-primary underline-offset-4 hover:underline">Give the agent its first task</Link>.
        </Empty>
      )}
      {tasks && tasks.length > 0 && (
        <div className="rounded-lg border bg-card">
          <Table className="table-fixed">
            <TableHeader>
              <TableRow>
                <TableHead className="w-40">Status</TableHead>
                <TableHead>Task</TableHead>
                <TableHead className="hidden w-60 md:table-cell">Repository</TableHead>
                <TableHead className="hidden w-48 lg:table-cell">By</TableHead>
                <TableHead className="w-28 text-right">Started</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {tasks.map((t) => (
                <TableRow key={t.id} className="cursor-pointer" onClick={() => navigate("/tasks/" + t.id)}>
                  <TableCell>
                    <StatusBadge status={t.status} />
                  </TableCell>
                  <TableCell className="max-w-0 whitespace-normal">
                    <Link to={"/tasks/" + t.id} className="block truncate font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                      {taskTitle(t)}
                    </Link>
                    {t.pr_url ? (
                      <span className="mt-0.5 flex items-center gap-1 truncate text-xs text-success">
                        <GitPullRequest className="size-3" aria-hidden /> pull request #{t.pr_number}
                        {t.pr_draft && " (draft)"}
                      </span>
                    ) : (
                      t.branch && (
                        <span className="mt-0.5 flex items-center gap-1 truncate font-mono text-xs text-muted-foreground">
                          <GitBranch className="size-3" aria-hidden /> {t.branch}
                        </span>
                      )
                    )}
                  </TableCell>
                  <TableCell className="hidden truncate font-mono text-xs md:table-cell">
                    {t.repo_path}
                    <span className="text-muted-foreground">@{t.base_branch}</span>
                  </TableCell>
                  <TableCell className="hidden truncate text-xs text-muted-foreground lg:table-cell">
                    {t.created_by.replace(/^(github|gitlab):/, "@")}
                    {t.source === "issue" && t.issue_number ? <span className="block">issue #{t.issue_number}</span> : null}
                  </TableCell>
                  <TableCell className="text-right text-xs text-muted-foreground">
                    <span className="block" title={t.created_at}>
                      {ago(t.created_at)}
                    </span>
                    {t.started_at && <span className="block">{duration(t.started_at, t.finished_at)}</span>}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
      {tasks && (offset > 0 || tasks.length === PAGE) && (
        <div className="mt-4 flex justify-end gap-2">
          <Button variant="outline" size="sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>
            Newer
          </Button>
          <Button variant="outline" size="sm" disabled={tasks.length < PAGE} onClick={() => setOffset(offset + PAGE)}>
            Older
          </Button>
        </div>
      )}
    </>
  );
}

export function taskTitle(t: Task): string {
  const p = PERSONAS.find((p) => p.name === t.persona);
  if (t.kind === "scan") return "Scan: " + (t.task ? firstLine(t.task) : p ? p.title.replace(/^.*: /, "") : t.persona || "problems of every kind");
  if (t.task) return firstLine(t.task);
  return (p ? p.title : t.persona || "Task") + " (default task)";
}
