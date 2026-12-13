import type { ReactNode } from "react";
import { AlertCircle, CheckCircle2, CircleDashed, CircleSlash, Clock, Loader2, PauseCircle, XCircle } from "lucide-react";
import { cn } from "@/lib/utils";
import type { TaskStatus } from "@/types";

const STATUS: Record<TaskStatus, { label: string; className: string; icon: typeof Clock }> = {
  queued: { label: "Queued", className: "bg-muted text-muted-foreground", icon: Clock },
  running: { label: "Running", className: "bg-primary/12 text-primary", icon: Loader2 },
  done: { label: "Done", className: "bg-success-soft text-success", icon: CheckCircle2 },
  failed: { label: "Failed", className: "bg-danger-soft text-destructive", icon: XCircle },
  budget_exceeded: { label: "Budget exceeded", className: "bg-warning-soft text-warning", icon: CircleDashed },
  awaiting_approval: { label: "Awaiting approval", className: "bg-warning-soft text-warning", icon: PauseCircle },
  usage_error: { label: "Invalid task", className: "bg-danger-soft text-destructive", icon: AlertCircle },
  cancelled: { label: "Cancelled", className: "bg-muted text-muted-foreground", icon: CircleSlash },
  error: { label: "Error", className: "bg-danger-soft text-destructive", icon: AlertCircle },
};

export function StatusBadge({ status, className }: { status: TaskStatus; className?: string }) {
  const s = STATUS[status] ?? STATUS.error;
  const Icon = s.icon;
  return (
    <span className={cn("inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap", s.className, className)}>
      <Icon className={cn("size-3.5", status === "running" && "animate-spin")} aria-hidden />
      {s.label}
    </span>
  );
}

export function PageHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-start justify-between gap-4">
      <div className="min-w-0">
        <h1 className="text-xl font-semibold tracking-tight">{title}</h1>
        {description && <p className="mt-1 text-sm text-muted-foreground">{description}</p>}
      </div>
      {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
    </div>
  );
}

export function ErrorNote({ error }: { error?: string | null }) {
  if (!error) return null;
  return (
    <div role="alert" className="mb-4 flex items-start gap-2 rounded-md border border-destructive/30 bg-danger-soft px-3 py-2 text-sm text-destructive">
      <AlertCircle className="mt-0.5 size-4 shrink-0" aria-hidden />
      <span>{error}</span>
    </div>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="rounded-lg border border-dashed px-6 py-10 text-center text-sm text-muted-foreground">{children}</div>;
}

export function Field({ label, hint, children, htmlFor }: { label: string; hint?: ReactNode; children: ReactNode; htmlFor?: string }) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={htmlFor} className="text-sm font-medium">
        {label}
      </label>
      {children}
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  );
}

// Select is a native select styled like the inputs (no portal, so it works
// under the strict CSP).
export function Select(props: React.ComponentProps<"select">) {
  return (
    <select
      {...props}
      className={cn(
        "h-9 w-full rounded-md border border-input bg-transparent px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 dark:bg-input/30",
        props.className,
      )}
    />
  );
}
