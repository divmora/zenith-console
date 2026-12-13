import { useEffect, useState, type FormEvent } from "react";
import { CheckCircle2, Lock } from "lucide-react";
import { get, put } from "@/api";
import { useMe } from "@/App";
import { ErrorNote, PageHeader } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Textarea } from "@/components/ui/textarea";
import { when } from "@/format";
import { FEATURE_TITLES, type LicenseStatus } from "@/types";

const STATE: Record<LicenseStatus["state"], string> = {
  none: "Free core (no licence key)",
  active: "Active",
  grace: "Expired: in the grace period",
  expired: "Expired: running the free core",
  invalid: "Key rejected: running the free core",
};

export default function LicensePage() {
  const me = useMe();
  const [st, setSt] = useState<LicenseStatus | null>(null);
  const [key, setKey] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    get<LicenseStatus>("/api/v1/license")
      .then(setSt)
      .catch((e) => setError(e.message));
  }, []);

  async function save(value: string) {
    setBusy(true);
    setError("");
    try {
      setSt(await put<LicenseStatus>("/api/v1/license", { key: value }));
      setKey("");
    } catch (e) {
      setError((e as Error).message);
    }
    setBusy(false);
  }
  function submit(e: FormEvent) {
    e.preventDefault();
    void save(key);
  }

  if (!st) return <ErrorNote error={error} />;
  const limit = (n: number, unit: string) => (n === 0 ? "unlimited" : `${n} ${unit}`);
  return (
    <>
      <PageHeader title="Licence" description="The console is free to self-host. A Divmora licence key unlocks the paid features in every environment." />
      <ErrorNote error={error} />
      <div className="grid gap-6 md:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle className="text-base">{STATE[st.state]}</CardTitle>
            {st.customer && (
              <CardDescription>
                {st.customer}, {st.plan} plan{st.expires_at && <>, until {when(st.expires_at)}</>}
                {st.state === "grace" && st.grace_until && <> (works until {when(st.grace_until)})</>}
              </CardDescription>
            )}
          </CardHeader>
          <CardContent className="space-y-2 text-sm">
            {st.error && <p className="text-destructive">{st.error}</p>}
            <p>Tasks at once: {limit(st.limits.concurrency, "")}</p>
            <p>Code hosts: {limit(st.limits.hosts, "")}</p>
            <p>History: {st.limits.retention_days === 0 ? "kept" : `${st.limits.retention_days} days`}</p>
            {st.source && <p className="text-xs text-muted-foreground">Key from {st.source === "env" ? "the environment" : "this page"}.</p>}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Paid features</CardTitle>
          </CardHeader>
          <CardContent>
            <ul className="space-y-1.5 text-sm">
              {Object.entries(FEATURE_TITLES).map(([f, title]) => {
                const on = st.features.includes(f);
                return (
                  <li key={f} className="flex items-center gap-2">
                    {on ? <CheckCircle2 className="size-4 text-success" /> : <Lock className="size-4 text-muted-foreground" />}
                    <span className={on ? "" : "text-muted-foreground"}>{title}</span>
                  </li>
                );
              })}
            </ul>
          </CardContent>
        </Card>
      </div>
      {me.role === "admin" && st.source !== "env" && (
        <Card className="mt-6">
          <CardHeader>
            <CardTitle className="text-base">Licence key</CardTitle>
            <CardDescription>
              Paste the key from Divmora. Questions: <a className="text-primary hover:underline" href="mailto:licensing@divmora.com">licensing@divmora.com</a>
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={submit} className="space-y-3">
              <Textarea value={key} onChange={(e) => setKey(e.target.value)} rows={3} className="font-mono text-xs" placeholder="DIV1…" />
              <div className="flex gap-2">
                <Button type="submit" disabled={busy || !key.trim()}>
                  Install key
                </Button>
                {st.state !== "none" && (
                  <Button type="button" variant="outline" disabled={busy} onClick={() => confirm("Remove the licence key?") && save("")}>
                    Remove key
                  </Button>
                )}
              </div>
            </form>
          </CardContent>
        </Card>
      )}
    </>
  );
}
