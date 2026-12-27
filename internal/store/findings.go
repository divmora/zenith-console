package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
)

// KindScan marks a task that runs `zenith scan`: it changes nothing and
// adds to the repository's findings.
const KindScan = "scan"

// SourceFinding marks a task started from a finding (Task.FindingID).
const SourceFinding = "finding"

// Finding statuses.
const (
	FindingOpen       = "open"
	FindingInProgress = "in_progress" // a task works on it, or its pull request waits to be merged
	FindingFixed      = "fixed"       // the pull request was merged
	FindingDismissed  = "dismissed"
)

// FindingStatuses lists every status.
var FindingStatuses = []string{FindingOpen, FindingInProgress, FindingFixed, FindingDismissed}

// States of a finding's pull request.
const (
	PROpen   = "open"
	PRMerged = "merged"
	PRClosed = "closed" // without being merged
)

// Finding is a problem scans found in a repository. Its texts are a
// model's, written after reading untrusted code: data, never instructions.
type Finding struct {
	ID       string `json:"id"`
	RepoID   string `json:"repo_id"`
	RepoPath string `json:"repo_path"`
	protocol.Finding
	Persona     string    `json:"persona,omitempty"` // the scan's
	BaseBranch  string    `json:"base_branch"`
	BaseSHA     string    `json:"base_sha,omitempty"`     // the commit the lines are of
	ScanTaskID  string    `json:"scan_task_id,omitempty"` // the last scan that reported it
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`

	Status string `json:"status"`
	// The last task started from it, and that task's pull request.
	TaskID    string     `json:"task_id,omitempty"`
	StartedBy string     `json:"started_by,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	PRURL     string     `json:"pr_url,omitempty"`
	PRNumber  int        `json:"pr_number,omitempty"`
	PRState   string     `json:"pr_state,omitempty"`

	DismissedBy   string     `json:"dismissed_by,omitempty"`
	DismissedAt   *time.Time `json:"dismissed_at,omitempty"`
	DismissReason string     `json:"dismiss_reason,omitempty"`
	FixedAt       *time.Time `json:"fixed_at,omitempty"`
}

// Scan is the scan that found some findings.
type Scan struct {
	RepoID     string
	TaskID     string
	Persona    string
	BaseBranch string
	BaseSHA    string
	StartedAt  time.Time
}

// FindingFilter selects findings; an empty field selects all.
type FindingFilter struct {
	RepoID     string
	RepoIDs    []string // only these repositories, on top of RepoID
	Severities []string
	Categories []string
	Statuses   []string
	Limit      int // 0 = no limit
	Offset     int
}

// FindingStore keeps the problems scans found.
type FindingStore interface {
	// SaveFindings adds a scan's findings and says how many are new. One
	// that the repository already has (by fingerprint) is updated instead:
	// it keeps its status, but a fixed one opens again when the scan started
	// after the fix was merged. ErrNotFound when the repository is gone.
	SaveFindings(ctx context.Context, s Scan, fs []protocol.Finding) (int, error)
	GetFinding(ctx context.Context, id string) (Finding, error)
	// ListFindings returns the page of matching findings, most severe
	// first, and how many match in all.
	ListFindings(ctx context.Context, f FindingFilter) ([]Finding, int, error)
	// StartFinding creates t to work on an open finding, which is then in
	// progress. ErrConflict when it isn't open.
	StartFinding(ctx context.Context, id string, t Task) (Task, error)
	// DismissFinding dismisses an open finding, or one in progress whose
	// task isn't running; ErrConflict otherwise.
	DismissFinding(ctx context.Context, id, by, reason string) (Finding, error)
	// ReopenFinding opens a finding again. ErrConflict when it is open or
	// its task is running.
	ReopenFinding(ctx context.Context, id string) (Finding, error)
	// SyncFindings brings findings in line with the tasks started from
	// them: open again when the task ended without a change, in progress
	// when it goes on after all, and with its pull request once there is
	// one. It is safe to repeat.
	SyncFindings(ctx context.Context) error
	// ClaimPullRequestChecks returns up to limit findings whose open pull
	// request wasn't checked since before, and marks them checked now, so
	// instances sharing the database don't check the same ones.
	ClaimPullRequestChecks(ctx context.Context, before time.Time, limit int) ([]Finding, error)
	// ClosePullRequest records that a finding's pull request was merged
	// (state PRMerged, at that time: the finding is fixed) or closed without
	// it (PRClosed: the finding is open again). It reports whether anything
	// changed: false when the finding has another pull request by now.
	ClosePullRequest(ctx context.Context, id, prURL, state string, at time.Time) (bool, error)
}

// cleanFinding removes what PostgreSQL's text can't hold.
func cleanFinding(f protocol.Finding) protocol.Finding {
	for _, s := range []*string{&f.Fingerprint, &f.Title, &f.Path, &f.Evidence, &f.Description, &f.SuggestedFix, &f.HowToCheck} {
		*s = strings.ReplaceAll(strings.ToValidUTF8(*s, "\uFFFD"), "\x00", "\uFFFD")
	}
	return f
}

// severityNames are the severities, most severe first.
func severityNames() []string {
	var out []string
	for _, s := range protocol.Severities() {
		out = append(out, string(s))
	}
	return out
}

// severityRank orders severities: 1 is the most severe; unknown ones last.
func severityRank(s protocol.Severity) int {
	if i := slices.Index(protocol.Severities(), s); i >= 0 {
		return i + 1
	}
	return len(protocol.Severities()) + 1
}

// taskActive reports whether a task runs, will run, or is publishing.
func taskActive(t Task) bool { return !Finished(t.Status) || t.PublishState == PublishRunning }
