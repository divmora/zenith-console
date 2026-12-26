import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { GitPullRequest, ScanSearch } from "lucide-react";
import { get, post } from "@/api";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { FindingStatusBadge, SeverityBadge } from "@/components/finding";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ago, when } from "@/format";
import { FINDING_CATEGORIES, FINDING_STATUSES, PERSONAS, SEVERITIES, type Finding, type ModelsList, type Repo, type Task } from "@/types";

const PAGE = 50;

export default function FindingsPage() {
  const navigate = useNavigate();
  // The filters are in the URL, so a filtered list can be linked to.
  const [params, setParams] = useSearchParams();
  const [data, setData] = useState<{ findings: Finding[]; total: number } | null>(null);
  const [repos, setRepos] = useState<Repo[] | null>(null);
  const [scanning, setScanning] = useState(false);
  const [error, setError] = useState("");
  const repoID = params.get("repo_id") ?? "";
  const severity = params.get("severity") ?? "";
  const category = params.get("category") ?? "";
  const status = params.get("status") ?? "open,in_progress";
  const offset = Number(params.get("offset")) || 0;

  useEffect(() => {
    get<Repo[]>("/api/v1/repos")
      .then(setRepos)
      .catch((e) => setError(e.message));
  }, []);
  useEffect(() => {
    let stop = false;
    const q = new URLSearchParams({ repo_id: repoID, severity, category, status: status === "all" ? "" : status, limit: String(PAGE), offset: String(offset) });
    const load = () =>
      get<{ findings: Finding[]; total: number }>("/api/v1/findings?" + q)
        .then((d) => !stop && (setData(d), setError("")))
        .catch((e) => !stop && setError(e.message));
    load();
    // Scans add findings and tasks change them: refresh while the page is open.
    const id = setInterval(load, 10000);
    return () => {
      stop = true;
      clearInterval(id);
    };
  }, [repoID, severity, category, status, offset]);

  function set(name: string, value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(name, value);
    else next.delete(name);
    if (name !== "offset") next.delete("offset");
    setParams(next, { replace: true });
  }
  const filtered = repoID !== "" || severity !== "" || category !== "" || params.has("status");

  return (
    <>
      <PageHeader
        title="Findings"
        description="Problems that scans found in your repositories. Pick one for the agent to work on, or dismiss it."
        actions={
          repos &&
          repos.length > 0 && (
            <Button variant={scanning ? "outline" : "default"} aria-expanded={scanning} onClick={() => setScanning(!scanning)}>
              <ScanSearch /> {scanning ? "Close" : "Scan a repository"}
            </Button>
          )
        }
      />
      <ErrorNote error={error} />
      {scanning && repos && <ScanForm repos={repos} initial={repoID} onError={setError} />}
      <div className="mb-4 grid grid-cols-2 gap-3 md:grid-cols-4">
        <Filter label="Repository" value={repoID} onChange={(v) => set("repo_id", v)}>
          <option value="">All repositories</option>
          {repos?.map((r) => (
            <option key={r.id} value={r.id}>
              {r.path}
            </option>
          ))}
        </Filter>
        <Filter label="Severity" value={severity} onChange={(v) => set("severity", v)}>
          <option value="">Any severity</option>
          {SEVERITIES.map((s) => (
            <option key={s.value} value={s.value}>
              {s.label}
            </option>
          ))}
        </Filter>
        <Filter label="Category" value={category} onChange={(v) => set("category", v)}>
          <option value="">Any category</option>
          {FINDING_CATEGORIES.map((c) => (
            <option key={c.value} value={c.value}>
              {c.label}
            </option>
          ))}
        </Filter>
        <Filter label="Status" value={status} onChange={(v) => set("status", v === "open,in_progress" ? "" : v)}>
          <option value="open,in_progress">Not fixed yet</option>
          {FINDING_STATUSES.map((s) => (
            <option key={s.value} value={s.value}>
              {s.label}
            </option>
          ))}
          <option value="all">Any status</option>
        </Filter>
      </div>
      {data && data.findings.length === 0 && (
        <Empty>
          {offset > 0 ? (
            "There is nothing on this page."
          ) : filtered ? (
            "No findings match these filters."
          ) : repos?.length === 0 ? (
            <>
              No repositories are allowed yet. An admin adds them on the{" "}
              <Link to="/repos" className="text-primary underline-offset-4 hover:underline">
                Repositories
              </Link>{" "}
              page.
            </>
          ) : (
            "No findings yet. Scan a repository to look for problems."
          )}
        </Empty>
      )}
      {data && data.findings.length > 0 && (
        <div className="rounded-lg border bg-card">
          <Table className="table-fixed">
            <TableHeader>
              <TableRow>
                <TableHead className="w-24">Severity</TableHead>
                <TableHead>Problem</TableHead>
                <TableHead className="hidden w-52 lg:table-cell">Repository</TableHead>
                <TableHead className="hidden w-32 md:table-cell">Category</TableHead>
                <TableHead className="w-32">Status</TableHead>
                <TableHead className="hidden w-28 text-right md:table-cell">Found</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {data.findings.map((f) => (
                <TableRow key={f.id} className="cursor-pointer" onClick={() => navigate("/findings/" + f.id)}>
                  <TableCell>
                    <SeverityBadge severity={f.severity} />
                  </TableCell>
                  <TableCell className="max-w-0 whitespace-normal">
                    <Link to={"/findings/" + f.id} className="block truncate font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                      {f.title}
                    </Link>
                    <span className="mt-0.5 block truncate font-mono text-xs text-muted-foreground">
                      {f.path}:{f.start_line}
                    </span>
                  </TableCell>
                  <TableCell className="hidden truncate font-mono text-xs lg:table-cell">{f.repo_path}</TableCell>
                  <TableCell className="hidden text-xs md:table-cell">{FINDING_CATEGORIES.find((c) => c.value === f.category)?.label ?? f.category}</TableCell>
                  <TableCell>
                    <FindingStatusBadge status={f.status} />
                    {f.status === "in_progress" && f.pr_url && (
                      <span className="mt-0.5 flex items-center gap-1 text-xs text-muted-foreground">
                        <GitPullRequest className="size-3" aria-hidden /> #{f.pr_number}
                      </span>
                    )}
                  </TableCell>
                  <TableCell className="hidden text-right text-xs text-muted-foreground md:table-cell" title={when(f.first_seen_at)}>
                    {ago(f.first_seen_at)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
      {data && (offset > 0 || data.total > PAGE) && (
        <div className="mt-4 flex items-center justify-end gap-2">
          <span className="mr-2 text-xs text-muted-foreground">
            {data.findings.length > 0 && `${offset + 1} to ${offset + data.findings.length} of `}
            {data.total}
          </span>
          <Button variant="outline" size="sm" disabled={offset === 0} onClick={() => set("offset", String(Math.max(0, offset - PAGE) || ""))}>
            Previous
          </Button>
          <Button variant="outline" size="sm" disabled={offset + PAGE >= data.total} onClick={() => set("offset", String(offset + PAGE))}>
            Next
          </Button>
        </div>
      )}
    </>
  );
}

function Filter({ label, value, onChange, children }: { label: string; value: string; onChange: (v: string) => void; children: ReactNode }) {
  return (
    <Select aria-label={label} value={value} onChange={(e) => onChange(e.target.value)}>
      {children}
    </Select>
  );
}

function ScanForm({ repos, initial, onError }: { repos: Repo[]; initial: string; onError: (e: string) => void }) {
  const navigate = useNavigate();
  const [repoID, setRepoID] = useState(initial || repos[0].id);
  const [persona, setPersona] = useState("");
  const [text, setText] = useState("");
  const [model, setModel] = useState("");
  const [models, setModels] = useState<ModelsList | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    get<ModelsList>("/api/v1/models")
      .then(setModels)
      .catch(() => undefined);
  }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    onError("");
    try {
      const t = await post<Task>("/api/v1/tasks", { kind: "scan", repo_id: repoID, persona, task: text, model });
      navigate("/tasks/" + t.id);
    } catch (err) {
      onError((err as Error).message);
      setBusy(false);
    }
  }

  return (
    <Card className="mb-6">
      <CardContent>
        <form onSubmit={submit} className="space-y-5">
          <div className="grid gap-5 sm:grid-cols-3">
            <Field label="Repository" htmlFor="scan-repo">
              <Select id="scan-repo" value={repoID} onChange={(e) => setRepoID(e.target.value)}>
                {repos.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.path}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label="Look for" htmlFor="scan-persona">
              <Select id="scan-persona" value={persona} onChange={(e) => setPersona(e.target.value)}>
                <option value="">Problems of every kind</option>
                {PERSONAS.map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.title}
                  </option>
                ))}
              </Select>
            </Field>
            {models && models.profiles.length > 0 && (
              <Field label="Model" htmlFor="scan-model">
                <Select id="scan-model" value={model} onChange={(e) => setModel(e.target.value)}>
                  <option value="">Default ({models.default})</option>
                  {models.profiles
                    .filter((p) => p.name !== models.default)
                    .map((p) => (
                      <option key={p.name} value={p.name}>
                        {p.name}
                      </option>
                    ))}
                </Select>
              </Field>
            )}
          </div>
          <Field label="Where or what (optional)" htmlFor="scan-task" hint="The agent only reads the code. Problems that are already in the list aren't added again.">
            <Input id="scan-task" value={text} onChange={(e) => setText(e.target.value)} maxLength={20000} placeholder="Only look at internal/api" />
          </Field>
          <div className="flex justify-end">
            <Button type="submit" disabled={busy || !repoID}>
              {busy ? "Starting…" : "Start scan"}
            </Button>
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
