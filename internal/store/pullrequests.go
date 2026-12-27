package store

import (
	"context"
	"strings"
	"time"

	"github.com/divmora/zenith/pkg/protocol"
)

// KindRevise marks a task that runs `zenith revise`: it adds a commit to a
// pull request the console opened (Task.PullRequestID).
const KindRevise = "revise"

// Sources of revise tasks.
const (
	SourceReview = "review" // comments on the pull request
	SourceCI     = "ci"     // its failing CI
)

// PullRequest is a pull request (GitLab: merge request) the console opened.
type PullRequest struct {
	ID         string    `json:"id"`
	RepoID     string    `json:"repo_id"`
	HostID     string    `json:"host_id"`
	RepoPath   string    `json:"repo_path"`
	Number     int       `json:"number"`
	URL        string    `json:"url"`
	Branch     string    `json:"branch"`
	BaseBranch string    `json:"base_branch"`
	TaskID     string    `json:"task_id,omitempty"` // the task that opened it, while it exists
	Model      string    `json:"model,omitempty"`   // that task's, which revise tasks use too
	State      string    `json:"state"`             // as last seen: PROpen, PRMerged or PRClosed
	CreatedAt  time.Time `json:"created_at"`

	// Fixing its failing CI: how many fixes were tried since CI last
	// passed, the CI result (hosts.CI.Key) and the task of the last one, and
	// whether the console gave up until CI passes again.
	CIAttempts int    `json:"ci_attempts,omitempty"`
	CIKey      string `json:"-"`
	CITaskID   string `json:"ci_task_id,omitempty"`
	CIStopped  bool   `json:"ci_stopped,omitempty"`
}

// ReviseInput is what a revise task reacts to, stored with the task. All of
// it is untrusted.
type ReviseInput struct {
	Comments []ReviewComment `json:"comments,omitempty"`
	Logs     []CILog         `json:"logs,omitempty"`
}

// ReviewComment is a comment on a pull request, and where a reply to it goes.
// zenith gets only the protocol.Comment.
type ReviewComment struct {
	protocol.Comment
	Kind    string `json:"kind,omitempty"`     // CommentThread or CommentGeneral
	ReplyTo string `json:"reply_to,omitempty"` // the thread, for CommentThread
}

// Kinds of review comments.
const (
	CommentThread  = "thread"  // in a thread, where the reply goes too
	CommentGeneral = "general" // on the pull request as a whole
)

// Prefixes of the IDs of comments that are not in a thread: GitHub numbers
// those, comments in threads and reviews separately.
const (
	GeneralCommentPrefix = "comment-"
	ReviewSummaryPrefix  = "review-"
)

// MaxTaskComments is how many review comments one task takes (zenith's limit).
const MaxTaskComments = 100

// CILog is the log of a failed CI job.
type CILog struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// clean removes what PostgreSQL's JSON can't hold.
func (in ReviseInput) clean() ReviseInput {
	fix := func(s string) string { return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD") }
	out := ReviseInput{}
	for _, c := range in.Comments {
		c.Author, c.Path, c.DiffHunk, c.Body = fix(c.Author), fix(c.Path), fix(c.DiffHunk), fix(c.Body)
		out.Comments = append(out.Comments, c)
	}
	for _, l := range in.Logs {
		out.Logs = append(out.Logs, CILog{Name: fix(l.Name), Text: fix(l.Text)})
	}
	return out
}

// PullRequestStore keeps the pull requests the console opened. FinishPublish
// adds them.
type PullRequestStore interface {
	GetPullRequest(ctx context.Context, id string) (PullRequest, error)
	// FindPullRequest returns ErrNotFound for one the console didn't open.
	FindPullRequest(ctx context.Context, repoID string, number int) (PullRequest, error)
	// StartRevise queues t to work on the pull request: t's repository,
	// branches, pull request and (when empty) model are filled in. Several may wait for one pull
	// request; ClaimTask runs them one after the other.
	StartRevise(ctx context.Context, pullRequestID string, t Task, in ReviseInput) (Task, error)
	// QueueReviewComments gives review comments to a revise task and says how
	// many of them no task had yet; without any, nothing happens. They join
	// the task that t.CreatedBy's comments on this pull request already wait
	// in, or t is queued for them as StartRevise does. Either way the task
	// starts no earlier than startAfter.
	QueueReviewComments(ctx context.Context, pullRequestID string, t Task, comments []ReviewComment, startAfter time.Time) (Task, int, error)
	// TaskReviseInput returns what a revise task was started with.
	TaskReviseInput(ctx context.Context, taskID string) (ReviseInput, error)

	// SetPullRequestState records the state seen at the code host.
	SetPullRequestState(ctx context.Context, id, state string) error
	// ClaimCIChecks returns up to limit open pull requests of repositories
	// with FixCI whose CI wasn't checked since before, and marks them checked
	// now. Those a task works on, or will, are left out.
	ClaimCIChecks(ctx context.Context, before time.Time, limit int) ([]PullRequest, error)
	// StartCIFix is StartRevise for the failing CI result key, and counts as
	// one more attempt. ErrConflict when p is out of date or a task works on
	// the pull request, or will.
	StartCIFix(ctx context.Context, p PullRequest, key string, t Task, in ReviseInput) (Task, error)
	// StopCIFixes records that the console gave up on the CI.
	StopCIFixes(ctx context.Context, id string) error
	// ResetCIFixes forgets the attempts: CI passed.
	ResetCIFixes(ctx context.Context, id string) error
}

// reviseTask fills in t for work on p.
func reviseTask(p PullRequest, t Task) Task {
	t.Kind, t.PullRequestID, t.RepoID, t.HostID, t.RepoPath, t.BaseBranch = KindRevise, p.ID, p.RepoID, p.HostID, p.RepoPath, p.BaseBranch
	t.PRURL, t.PRNumber = p.URL, p.Number
	if t.Model == "" {
		t.Model = p.Model
	}
	return t
}
