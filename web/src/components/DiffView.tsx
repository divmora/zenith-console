import { useMemo } from "react";
import { cn } from "@/lib/utils";

interface FileDiff {
  path: string;
  status: "added" | "deleted" | "renamed" | "modified";
  lines: string[];
  adds: number;
  dels: number;
}

// parse splits a unified `git diff` into files.
export function parseDiff(diff: string): FileDiff[] {
  const files: FileDiff[] = [];
  let cur: FileDiff | null = null;
  let inHunk = false;
  for (const line of diff.split("\n")) {
    if (line.startsWith("diff --git ")) {
      const m = /^diff --git a\/(.*) b\/(.*)$/.exec(line);
      cur = { path: m ? m[2] : line.slice(11), status: "modified", lines: [], adds: 0, dels: 0 };
      files.push(cur);
      inHunk = false;
      continue;
    }
    if (!cur) continue;
    if (!inHunk) {
      if (line.startsWith("new file")) cur.status = "added";
      else if (line.startsWith("deleted file")) cur.status = "deleted";
      else if (line.startsWith("rename from")) cur.status = "renamed";
      if (line.startsWith("@@")) inHunk = true;
      else continue;
    }
    cur.lines.push(line);
    if (line.startsWith("+")) cur.adds++;
    else if (line.startsWith("-")) cur.dels++;
  }
  return files;
}

export function DiffView({ diff }: { diff: string }) {
  const files = useMemo(() => parseDiff(diff), [diff]);
  if (files.length === 0) return <p className="text-sm text-muted-foreground">No changes.</p>;
  return (
    <div className="space-y-4">
      {files.map((f) => (
        <div key={f.path} className="overflow-hidden rounded-lg border bg-card">
          <div className="flex items-center justify-between gap-2 border-b bg-muted/50 px-3 py-2 text-sm">
            <span className="truncate font-mono">{f.path}</span>
            <span className="shrink-0 text-xs">
              {f.status !== "modified" && <span className="mr-2 text-muted-foreground">{f.status}</span>}
              <span className="text-success">+{f.adds}</span> <span className="text-destructive">−{f.dels}</span>
            </span>
          </div>
          {f.lines.length === 0 ? (
            <p className="px-3 py-2 text-xs text-muted-foreground">Binary file or mode change only.</p>
          ) : (
            <pre className="overflow-x-auto text-xs leading-5">
              {f.lines.map((l, i) => (
                <div
                  key={i}
                  className={cn(
                    "px-3 whitespace-pre",
                    l.startsWith("@@") && "diff-hunk",
                    l.startsWith("+") && "diff-add",
                    l.startsWith("-") && "diff-del",
                  )}
                >
                  {l || " "}
                </div>
              ))}
            </pre>
          )}
        </div>
      ))}
    </div>
  );
}
