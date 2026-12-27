// Types of the console API (internal/server) and zenith's events and result
// (github.com/divmora/zenith/pkg/protocol).

export type Role = "admin" | "approver" | "member";

export interface Me {
  email: string;
  name: string;
  role: Role;
  csrf: string;
  version: string;
  license: { state: string; plan?: string };
}

export interface Host {
  id: string;
  platform: "github" | "gitlab";
  name: string;
  base_url: string;
  api_url?: string;
  token_env: string;
  token_set: boolean;
  webhook_secret_env?: string;
  webhook_url?: string;
  webhook_secret_set?: boolean;
  trigger_label?: string;
  created_by: string;
  created_at: string;
}

export interface Repo {
  id: string;
  host_id: string;
  path: string;
  default_branch: string;
  created_by: string;
  created_at: string;
  fix_ci: boolean;
  all_review_comments: boolean;
}

export interface SandboxImages {
  default: string;
  images: string[];
}

export interface RepoVariable {
  name: string;
  value?: string;
  secret_env?: string;
  agent?: boolean;
  secret_set?: boolean;
}

export interface RepoEnvironment {
  image: string;
  setup_script: string;
  variables: RepoVariable[];
}

export type TaskStatus =
  | "queued"
  | "running"
  | "done"
  | "failed"
  | "budget_exceeded"
  | "awaiting_approval"
  | "usage_error"
  | "cancelled"
  | "error";

export interface Task {
  id: string;
  repo_id?: string;
  host_id?: string;
  repo_path: string;
  base_branch: string;
  kind?: "scan" | "revise" | "setup";
  pull_request_id?: string;
  finding_id?: string;
  task: string;
  persona?: string;
  model?: string;
  status: TaskStatus;
  exit_code?: number;
  error?: string;
  created_by: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  cancel_requested?: boolean;
  cancelled_by?: string;
  image?: string;
  result?: Result;
  branch?: string;
  commit_sha?: string;
  diff_truncated?: boolean;
  has_diff: boolean;
  has_bundle: boolean;
  has_checkpoint: boolean;
  approve_plan?: boolean;
  source?: "issue" | "schedule" | "finding" | "review" | "ci";
  model_spec?: string;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  model_calls: number;
  cost_usd: number;
  issue_number?: number;
  issue_url?: string;
  resume_action?: "approve" | "feedback";
  resume_text?: string;
  resumed_by?: string;
  publish_state?: "running" | "done" | "failed";
  publish_error?: string;
  pr_url?: string;
  pr_number?: number;
  pr_draft?: boolean;
  published_by?: string;
  published_at?: string;
}

export interface Check {
  command: string;
  stage: string;
  round?: number;
  passed: boolean;
  exit_code: number;
  output?: string;
  duration_ms?: number;
  pre_existing?: boolean;
  required?: boolean;
  unavailable?: boolean;
}

export interface Usage {
  input_tokens: number;
  output_tokens: number;
  cached_input_tokens?: number;
  cache_write_tokens?: number;
  model_calls: number;
  cost?: number;
  currency?: string;
  review?: Usage; // the part of the rest that reviewing the change used
}

// ReviewRemark is one thing zenith's review of the change found.
export interface ReviewRemark {
  id: string;
  kind: string;
  severity: Severity;
  title: string;
  detail: string;
  path?: string;
  line?: number;
  round: number;
  resolved: boolean;
}

export interface Review {
  status: "completed" | "incomplete";
  error?: string;
  model: string;
  rounds: number;
  sent_back?: number;
  diff_truncated?: boolean;
  remarks?: ReviewRemark[];
}

// HandledComment says what a run did about a review comment.
export interface HandledComment {
  id: string;
  author?: string;
  path?: string;
  line?: number;
  outcome: "changed" | "not_changed" | "unanswered";
  note?: string;
}

export interface Result {
  status: string;
  summary?: string;
  plan?: string;
  error?: string;
  task: string;
  persona?: string;
  model: string;
  branch?: string;
  base_sha?: string;
  commit_sha?: string;
  files?: string[];
  checks?: Check[];
  verified?: boolean;
  warnings?: string[];
  uncovered_files?: string[];
  files_by_commands?: string[];
  comments?: HandledComment[];
  secret_findings?: { path: string; line: number; rule: string }[];
  findings?: ReportedFinding[];
  review?: Review;
  steps: number;
  usage: Usage;
  started_at?: string;
  finished_at?: string;
}

// Setup is the console's own event about a repository's setup script.
export interface Setup {
  state: "running" | "done" | "failed" | "cached";
  exit_code?: number;
  output?: string;
  truncated?: boolean;
  duration_ms?: number;
  reverted?: string[];
}

export interface ZenithEvent {
  v: number;
  seq: number;
  time?: string;
  type: string;
  step?: number;
  phase?: string;
  text?: string;
  model?: string;
  tool?: { id: string; name: string; input?: unknown; output?: string; is_error?: boolean; duration_ms?: number };
  usage?: Usage;
  commit?: { sha: string; branch?: string; message?: string; files?: string[] };
  check?: Check;
  finding?: ReportedFinding;
  review?: Review;
  setup?: Setup;
  result?: Result;
}

export type Severity = "critical" | "high" | "medium" | "low";
export type FindingStatus = "open" | "in_progress" | "fixed" | "dismissed";

// ReportedFinding is a problem as zenith reports it.
export interface ReportedFinding {
  fingerprint: string;
  title: string;
  category: string;
  severity: Severity;
  confidence: string;
  path: string;
  start_line: number;
  end_line: number;
  evidence: string;
  description: string;
  suggested_fix: string;
  how_to_check: string;
}

export interface Finding extends ReportedFinding {
  id: string;
  repo_id: string;
  repo_path: string;
  persona?: string;
  base_branch: string;
  base_sha?: string;
  scan_task_id?: string;
  first_seen_at: string;
  last_seen_at: string;
  status: FindingStatus;
  task_id?: string;
  started_by?: string;
  started_at?: string;
  pr_url?: string;
  pr_number?: number;
  pr_state?: "open" | "merged" | "closed";
  dismissed_by?: string;
  dismissed_at?: string;
  dismiss_reason?: string;
  fixed_at?: string;
}

export const SEVERITIES: { value: Severity; label: string }[] = [
  { value: "critical", label: "Critical" },
  { value: "high", label: "High" },
  { value: "medium", label: "Medium" },
  { value: "low", label: "Low" },
];

export const FINDING_STATUSES: { value: FindingStatus; label: string }[] = [
  { value: "open", label: "Open" },
  { value: "in_progress", label: "In progress" },
  { value: "fixed", label: "Fixed" },
  { value: "dismissed", label: "Dismissed" },
];

export const FINDING_CATEGORIES: { value: string; label: string }[] = [
  { value: "security", label: "Security" },
  { value: "bug", label: "Bug" },
  { value: "performance", label: "Performance" },
  { value: "ux", label: "UX" },
  { value: "maintainability", label: "Maintainability" },
  { value: "tests", label: "Tests" },
  { value: "docs", label: "Documentation" },
  { value: "other", label: "Other" },
];

export interface LicenseStatus {
  state: "none" | "active" | "grace" | "expired" | "invalid";
  source?: string;
  id?: string;
  customer?: string;
  plan?: string;
  expires_at?: string;
  grace_until?: string;
  features: string[];
  limits: { concurrency: number; hosts: number; retention_days: number };
  error?: string;
}

export const FEATURE_TITLES: Record<string, string> = {
  hosts: "Multiple code hosts and bot identities",
  schedules: "Scheduled and recurring persona runs",
  kubernetes: "Kubernetes executor",
  parallel: "Parallel tasks and priorities",
  budgets: "Token and cost budgets",
  policies: "Organisation-wide personas and task policies",
  sso_rules: "SSO domain and group rules, approver roles",
  metrics: "Long history and metrics",
  audit: "Audit log",
  egress: "Sandbox egress allowlist",
};

// zenith's built-in personas (`zenith personas`).
export const PERSONAS: { name: string; title: string }[] = [
  { name: "sentinel", title: "Sentinel: security" },
  { name: "bolt", title: "Bolt: performance" },
  { name: "palette", title: "Palette: UX and accessibility" },
  { name: "sweeper", title: "Sweeper: maintainability" },
  { name: "probe", title: "Probe: tests" },
  { name: "scribe", title: "Scribe: documentation" },
];

export interface ModelProfile {
  name: string;
  provider: string;
  model: string;
  api_key_env?: string;
  base_url?: string;
  region?: string;
  input_price: number;
  output_price: number;
  cached_input_price?: number; // unset = the input price
  cache_write_price?: number;
  key_set: boolean;
}

export interface Provider {
  name: string;
  key_env?: string;
  key_optional?: boolean;
  base_url_env?: string;
}

export interface ModelsList {
  profiles: ModelProfile[];
  default: string;
  fallback: string[];
  providers: Provider[];
  legacy_default?: string;
  key_prefix: string;
  review: ReviewChoice;
}

// ReviewChoice says how zenith reviews finished changes.
export interface ReviewChoice {
  off: boolean;
  model: string; // "" = the task's own model
  conflicts: string[]; // models whose tasks that model can't review
}

export interface RepoUsage {
  repo_path: string;
  tasks: number;
  input_tokens: number;
  output_tokens: number;
  cost_usd: number;
  review_tokens: number;
  review_cost_usd: number;
}

export interface UsageReport {
  since: string;
  days: number;
  repos: RepoUsage[];
  budgets: {
    daily_token_budget: number;
    repo_daily_token_budget: number;
    licensed: boolean;
    used_today: number;
    today_by_repo: RepoUsage[];
  };
}

export interface Schedule {
  id: string;
  name: string;
  repo_id: string;
  cron: string;
  task?: string;
  kind?: "scan";
  persona?: string;
  personas?: string[]; // these three are for scans
  areas?: string[];
  max_tokens?: number;
  scans?: AreaScan[];
  model?: string;
  approve_plan?: boolean;
  enabled: boolean;
  next_run_at?: string;
  last_run_at?: string;
  last_task_id?: string;
  created_by: string;
}

// AreaScan is the last scan of one area as one persona by a schedule.
export interface AreaScan {
  persona: string; // "" = problems of every kind
  area: string; // "" = the whole repository
  task_id?: string;
  covered: boolean;
  status?: TaskStatus;
  found: number;
  started_at?: string;
  scanned_at?: string;
  checked_at?: string;
  missing?: boolean;
}

export interface APIToken {
  id: string;
  name: string;
  service: boolean;
  email?: string; // the owner of a personal token
  scopes: string[];
  repo_ids: string[]; // empty = all
  created_by: string;
  created_at: string;
  expires_at: string;
  last_used_at?: string;
  mine: boolean;
  expired: boolean;
}

// NewAPIToken is the answer to creating one; token is never sent again.
export interface NewAPIToken extends APIToken {
  token: string;
}

// Notices is what a person or a channel wants to be told.
export interface Notices {
  events: string[];
  summary: "" | "daily" | "weekly"; // of new findings
  include_title: boolean;
}

export interface MyNotifications extends Notices {
  email: string;
  all_tasks: boolean;
  problem?: string; // why nothing can be sent
}

export interface NotificationChannel extends Notices {
  id: string;
  name: string;
  kind: "webhook" | "slack";
  url_env: string;
  secret_env?: string;
  repo_ids: string[]; // empty = all
  problem?: string; // what keeps it from working
  created_by: string;
  created_at: string;
}

export interface NotificationDelivery {
  id: string;
  channel_id?: string;
  recipient: string;
  event: string;
  message: { url: string; task?: { id: string; repo: string }; findings?: { total: number } };
  status: "queued" | "sent" | "failed";
  attempts: number;
  next_attempt_at: string;
  error?: string;
  created_at: string;
  sent_at?: string;
}

export interface AuditEntry {
  id: number;
  at: string;
  actor: string;
  action: string;
  target: string;
  details: Record<string, unknown>;
}

export interface DayStat {
  day: string;
  tasks: number;
  done: number;
  failed: number;
  cancelled: number;
  plans: number;
  published: number;
  input_tokens: number;
  output_tokens: number;
  cost_usd: number;
  avg_seconds: number;
}
