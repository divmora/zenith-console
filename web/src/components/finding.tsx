import { cn } from "@/lib/utils";
import { FINDING_STATUSES, SEVERITIES, type FindingStatus, type Severity } from "@/types";

const pill = "inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap";

const SEVERITY_CLASS: Record<Severity, string> = {
  critical: "bg-destructive text-white dark:bg-destructive/60",
  high: "bg-danger-soft text-destructive",
  medium: "bg-warning-soft text-warning",
  low: "bg-muted text-muted-foreground",
};

export function SeverityBadge({ severity }: { severity: Severity }) {
  return <span className={cn(pill, SEVERITY_CLASS[severity] ?? SEVERITY_CLASS.low)}>{SEVERITIES.find((s) => s.value === severity)?.label ?? severity}</span>;
}

const STATUS_CLASS: Record<FindingStatus, string> = {
  open: "border",
  in_progress: "bg-primary/12 text-primary",
  fixed: "bg-success-soft text-success",
  dismissed: "bg-muted text-muted-foreground",
};

export function FindingStatusBadge({ status }: { status: FindingStatus }) {
  return <span className={cn(pill, STATUS_CLASS[status])}>{FINDING_STATUSES.find((s) => s.value === status)?.label ?? status}</span>;
}
