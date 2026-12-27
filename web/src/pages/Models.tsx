import { useCallback, useEffect, useState, type FormEvent } from "react";
import { CheckCircle2, Pencil, Trash2, XCircle } from "lucide-react";
import { del, get, put } from "@/api";
import { useMe } from "@/App";
import { Empty, ErrorNote, Field, PageHeader, Select } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { ModelProfile, ModelsList, ReviewChoice } from "@/types";

export default function ModelsPage() {
  const me = useMe();
  const admin = me.role === "admin";
  const [data, setData] = useState<ModelsList | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<ModelProfile | null>(null);
  const load = useCallback(() => {
    get<ModelsList>("/api/v1/models")
      .then(setData)
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function run(fn: () => Promise<unknown>) {
    setError("");
    try {
      await fn();
      load();
      return true;
    } catch (e) {
      setError((e as Error).message);
      return false;
    }
  }
  if (!data) return <ErrorNote error={error} />;

  const setChoice = (def: string, fallback: string[]) => run(() => put("/api/v1/models", { default: def, fallback }));
  const toggleFallback = (name: string) => {
    const fb = data.fallback.includes(name) ? data.fallback.filter((f) => f !== name) : [...data.fallback, name];
    void setChoice(data.default, fb);
  };

  return (
    <>
      <PageHeader
        title="Models"
        description="The models tasks run with. Tasks use the default unless they pick another; when a model fails, zenith tries the fallbacks in order."
      />
      <ErrorNote error={error} />
      <Card className="mb-6">
        <CardContent>
          {data.profiles.length === 0 ? (
            <Empty>
              No model yet.{data.legacy_default && <> Tasks use <code>{data.legacy_default}</code> from ZENITH_CONSOLE_DEFAULT_MODEL until you add one.</>}
            </Empty>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Model</TableHead>
                  <TableHead>Key</TableHead>
                  <TableHead className="text-right">Price / M tokens</TableHead>
                  <TableHead className="w-28 text-center">Default</TableHead>
                  <TableHead className="w-28 text-center">Fallback</TableHead>
                  {admin && <TableHead className="w-20" />}
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.profiles.map((p) => {
                  const fbIndex = data.fallback.indexOf(p.name);
                  return (
                    <TableRow key={p.name}>
                      <TableCell className="font-medium">{p.name}</TableCell>
                      <TableCell className="font-mono text-xs">
                        {p.provider}:{p.model}
                        {p.region && <span className="block text-muted-foreground">{p.region}</span>}
                        {p.base_url && <span className="block truncate text-muted-foreground">{p.base_url}</span>}
                      </TableCell>
                      <TableCell className="text-xs">
                        <span className="inline-flex items-center gap-1">
                          {p.key_set ? <CheckCircle2 className="size-3.5 text-success" /> : <XCircle className="size-3.5 text-destructive" />}
                          <code>{keyLabel(p, data)}</code>
                        </span>
                      </TableCell>
                      <TableCell className="text-right text-xs">
                        <Prices profile={p} />
                      </TableCell>
                      <TableCell className="text-center">
                        <input
                          type="radio"
                          name="default"
                          aria-label={"Make " + p.name + " the default"}
                          className="size-4 accent-primary"
                          checked={data.default === p.name}
                          disabled={!admin}
                          onChange={() => setChoice(p.name, data.fallback.filter((f) => f !== p.name))}
                        />
                      </TableCell>
                      <TableCell className="text-center">
                        <label className="inline-flex items-center gap-1 text-xs">
                          <input
                            type="checkbox"
                            className="size-4 accent-primary"
                            checked={fbIndex >= 0}
                            disabled={!admin || data.default === p.name}
                            onChange={() => toggleFallback(p.name)}
                          />
                          {fbIndex >= 0 && fbIndex + 1}
                        </label>
                      </TableCell>
                      {admin && (
                        <TableCell className="text-right">
                          <Button variant="ghost" size="icon-sm" title={"Edit " + p.name} aria-label={"Edit " + p.name} onClick={() => setEditing(p)}>
                            <Pencil />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            title={"Remove " + p.name}
                            aria-label={"Remove " + p.name}
                            onClick={() => confirm(`Remove ${p.name}?`) && run(() => del("/api/v1/models/" + p.name))}
                          >
                            <Trash2 />
                          </Button>
                        </TableCell>
                      )}
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
      <ReviewCard data={data} admin={admin} onSave={(c) => run(() => put("/api/v1/review", c))} />
      {admin && (
        <ModelForm
          key={editing?.name ?? "new"}
          data={data}
          editing={editing}
          onDone={() => setEditing(null)}
          onSave={(name, body) => run(() => put("/api/v1/models/" + encodeURIComponent(name), body))}
        />
      )}
    </>
  );
}

// ReviewCard sets how zenith reviews a finished change.
function ReviewCard({ data, admin, onSave }: { data: ModelsList; admin: boolean; onSave: (c: Omit<ReviewChoice, "conflicts">) => void }) {
  const { off, model, conflicts } = data.review;
  const profile = data.profiles.find((p) => p.name === model);
  return (
    <Card className="mb-6">
      <CardHeader>
        <CardTitle className="text-base">Review of the change</CardTitle>
        <CardDescription>
          When the agent is done and the checks pass, a separate conversation looks for bugs, unasked changes and claims that nothing supports. Serious
          remarks go back to the agent before it commits. This uses extra tokens, which the Usage page shows, and needs zenith 0.5.0 or newer.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" className="size-4 accent-primary" checked={!off} disabled={!admin} onChange={(e) => onSave({ off: !e.target.checked, model })} />
          Review every change
        </label>
        {!off && (
          <div className="max-w-sm">
            <Field label="Reviewed by" htmlFor="review-model">
              <Select id="review-model" value={model} disabled={!admin} onChange={(e) => onSave({ off, model: e.target.value })}>
                <option value="">The task's own model</option>
                {data.profiles.map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        )}
        {!off && profile && !profile.key_set && (
          <p className="text-sm text-warning">
            The console has no key for {model} (<code>{keyLabel(profile, data)}</code>).
          </p>
        )}
        {!off && conflicts.length > 0 && (
          <p className="text-sm text-warning">
            Tasks with {conflicts.join(", ")} are reviewed by their own model: {model} needs another key, endpoint or region for the same provider, and a task
            can only have one.
          </p>
        )}
      </CardContent>
    </Card>
  );
}

function Prices({ profile: p }: { profile: ModelProfile }) {
  if (!p.input_price && !p.output_price && !p.cached_input_price && !p.cache_write_price) return <span className="text-muted-foreground">not set</span>;
  return (
    <>
      ${p.input_price} in · ${p.output_price} out
      {p.cached_input_price !== undefined && <span className="block text-muted-foreground">${p.cached_input_price} cached</span>}
      {p.cache_write_price !== undefined && <span className="block text-muted-foreground">${p.cache_write_price} cache write</span>}
    </>
  );
}

function keyLabel(p: ModelProfile, data: ModelsList): string {
  if (p.provider === "bedrock") return "AWS credentials";
  const prov = data.providers.find((x) => x.name === p.provider);
  return p.api_key_env || prov?.key_env || "no key";
}

function ModelForm({
  data,
  editing,
  onSave,
  onDone,
}: {
  data: ModelsList;
  editing: ModelProfile | null;
  onSave: (name: string, body: Record<string, unknown>) => Promise<boolean>;
  onDone: () => void;
}) {
  const [name, setName] = useState(editing?.name ?? "");
  const [provider, setProvider] = useState(editing?.provider ?? "bedrock");
  const [model, setModel] = useState(editing?.model ?? "");
  const [keyEnv, setKeyEnv] = useState(editing?.api_key_env ?? "");
  const [baseURL, setBaseURL] = useState(editing?.base_url ?? "");
  const [region, setRegion] = useState(editing?.region ?? "");
  const [inPrice, setInPrice] = useState(String(editing?.input_price ?? ""));
  const [outPrice, setOutPrice] = useState(String(editing?.output_price ?? ""));
  const [cachedPrice, setCachedPrice] = useState(String(editing?.cached_input_price ?? ""));
  const [writePrice, setWritePrice] = useState(String(editing?.cache_write_price ?? ""));
  const prov = data.providers.find((p) => p.name === provider);

  async function submit(e: FormEvent) {
    e.preventDefault();
    const ok = await onSave(name.trim(), {
      provider,
      model: model.trim(),
      api_key_env: keyEnv.trim(),
      base_url: baseURL.trim(),
      region: provider === "bedrock" ? region.trim() : "",
      input_price: Number(inPrice) || 0,
      output_price: Number(outPrice) || 0,
      cached_input_price: cachedPrice === "" ? null : Number(cachedPrice),
      cache_write_price: writePrice === "" ? null : Number(writePrice),
    });
    if (ok) {
      onDone();
      if (!editing) {
        setName("");
        setModel("");
      }
    }
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{editing ? `Edit ${editing.name}` : "Add a model"}</CardTitle>
        <CardDescription>
          Keys stay in the console's environment: name the variable that holds it, the provider's own (such as{" "}
          <code>ANTHROPIC_API_KEY</code>) or <code>{data.key_prefix}&lt;NAME&gt;</code>. The console passes it into the task's sandbox, where only
          zenith reads it; the agent's commands never see it. Bedrock uses the console's AWS credentials.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit} className="grid gap-4 sm:grid-cols-3">
          <Field label="Name" htmlFor="m-name" hint="What tasks pick, e.g. qwen-coder.">
            <Input id="m-name" value={name} onChange={(e) => setName(e.target.value)} required disabled={!!editing} className="font-mono" />
          </Field>
          <Field label="Provider" htmlFor="m-provider">
            <Select id="m-provider" value={provider} onChange={(e) => setProvider(e.target.value)}>
              {data.providers.map((p) => (
                <option key={p.name} value={p.name}>
                  {p.name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="Model ID" htmlFor="m-model" hint="The provider's ID, e.g. qwen.qwen3-coder-next.">
            <Input id="m-model" value={model} onChange={(e) => setModel(e.target.value)} required className="font-mono" />
          </Field>
          {prov?.key_env && (
            <Field label="Key variable" htmlFor="m-key" hint={prov.key_optional ? "Optional for this provider." : `Empty: ${prov.key_env}.`}>
              <Input id="m-key" value={keyEnv} onChange={(e) => setKeyEnv(e.target.value)} placeholder={prov.key_env} className="font-mono" />
            </Field>
          )}
          {provider === "bedrock" && (
            <Field label="Region" htmlFor="m-region" hint="Empty: the console's AWS_REGION.">
              <Input id="m-region" value={region} onChange={(e) => setRegion(e.target.value)} placeholder="us-east-1" className="font-mono" />
            </Field>
          )}
          {prov?.base_url_env && (
            <Field label="Endpoint (optional)" htmlFor="m-base" hint="For a proxy, a gateway or a self-hosted model.">
              <Input id="m-base" value={baseURL} onChange={(e) => setBaseURL(e.target.value)} placeholder="https://…" className="font-mono" />
            </Field>
          )}
          <Field label="Input price" htmlFor="m-in" hint="USD per million tokens, for cost reports.">
            <Input id="m-in" type="number" min="0" step="any" value={inPrice} onChange={(e) => setInPrice(e.target.value)} />
          </Field>
          <Field label="Output price" htmlFor="m-out" hint="USD per million tokens.">
            <Input id="m-out" type="number" min="0" step="any" value={outPrice} onChange={(e) => setOutPrice(e.target.value)} />
          </Field>
          <Field label="Cached input price (optional)" htmlFor="m-cached" hint="Input read from the prompt cache. Empty: the input price.">
            <Input id="m-cached" type="number" min="0" step="any" value={cachedPrice} onChange={(e) => setCachedPrice(e.target.value)} />
          </Field>
          <Field label="Cache write price (optional)" htmlFor="m-write" hint="Input written to the prompt cache. Empty: the input price.">
            <Input id="m-write" type="number" min="0" step="any" value={writePrice} onChange={(e) => setWritePrice(e.target.value)} />
          </Field>
          <div className="flex items-end gap-2 sm:col-span-3">
            <Button type="submit">{editing ? "Save" : "Add model"}</Button>
            {editing && (
              <Button type="button" variant="ghost" onClick={onDone}>
                Cancel
              </Button>
            )}
          </div>
        </form>
      </CardContent>
    </Card>
  );
}
