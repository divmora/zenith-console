import { useEffect, useState } from "react";
import { Lock } from "lucide-react";
import { APIError, get } from "@/api";
import { Empty, ErrorNote, PageHeader } from "@/components/common";
import { Card, CardContent } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { when } from "@/format";
import type { AuditEntry } from "@/types";

export default function AuditPage() {
  const [entries, setEntries] = useState<AuditEntry[] | null>(null);
  const [locked, setLocked] = useState(false);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState("");
  useEffect(() => {
    get<AuditEntry[]>("/api/v1/audit?limit=500")
      .then(setEntries)
      .catch((e) => (e instanceof APIError && e.status === 402 ? setLocked(true) : setError(e.message)));
  }, []);
  const shown = (entries ?? []).filter((e) => !filter || [e.actor, e.action, e.target].some((v) => v.toLowerCase().includes(filter.toLowerCase())));
  return (
    <>
      <PageHeader
        title="Audit log"
        description="Every sign-in and change, newest first. Recorded always; viewing it needs the audit feature."
        actions={
          entries && (
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Filter by who, what or target"
              className="h-9 w-64 rounded-md border bg-transparent px-3 text-sm"
            />
          )
        }
      />
      <ErrorNote error={error} />
      {locked && (
        <div className="flex items-start gap-2 rounded-md border bg-muted/50 px-3 py-2 text-sm">
          <Lock className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          The audit log is recorded, and viewing it needs a Divmora licence with the audit feature.
        </div>
      )}
      {entries && (
        <Card>
          <CardContent>
            {shown.length === 0 ? (
              <Empty>Nothing recorded{filter && " that matches"}.</Empty>
            ) : (
              <Table className="table-fixed">
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-44">When</TableHead>
                    <TableHead className="w-56">Who</TableHead>
                    <TableHead className="w-40">What</TableHead>
                    <TableHead>Details</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {shown.map((e) => (
                    <TableRow key={e.id}>
                      <TableCell className="text-xs">{when(e.at)}</TableCell>
                      <TableCell className="truncate text-xs">
                        {e.actor}
                        {typeof e.details?.api_token === "string" && !e.actor.startsWith("service:") && <span className="block truncate text-muted-foreground">with token {e.details.api_token}</span>}
                      </TableCell>
                      <TableCell>
                        <code className="text-xs">{e.action}</code>
                      </TableCell>
                      <TableCell className="truncate font-mono text-xs text-muted-foreground" title={JSON.stringify(e.details)}>
                        {e.target && <span className="text-foreground">{e.target} </span>}
                        {Object.keys(e.details ?? {}).length > 0 && JSON.stringify(e.details)}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
      )}
    </>
  );
}
