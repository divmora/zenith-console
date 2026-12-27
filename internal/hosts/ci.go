package hosts

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/divmora/zenith-console/internal/store"
)

// CIState is how a pull request's CI stands.
type CIState string

const (
	CINone    CIState = "" // nothing ran
	CIPending CIState = "pending"
	CIPassed  CIState = "passed"
	CIFailed  CIState = "failed"
)

// CI is the outcome of a pull request's CI: GitHub Actions or GitLab CI.
type CI struct {
	State CIState
	// Key names this result: another commit or pipeline has another one.
	Key    string
	Failed []CIJob
}

// CIJob is a failed job.
type CIJob struct {
	ID         int64
	Name       string // GitHub: "workflow / job"
	workflowID int64  // GitHub
}

type pipeline struct {
	ID     int64  `json:"id"`
	SHA    string `json:"sha"`
	Ref    string `json:"ref"`
	Status string `json:"status"`
}

type workflowRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	WorkflowID int64  `json:"workflow_id"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// repoAPI is the repository's API address.
func repoAPI(h store.Host, repoPath string) (string, error) {
	if h.Platform == store.PlatformGitLab {
		return APIBase(h) + "/projects/" + url.PathEscape(repoPath), nil
	}
	owner, name, ok := strings.Cut(repoPath, "/")
	if !ok {
		return "", errors.New("hosts: a GitHub repository is owner/name")
	}
	return APIBase(h) + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name), nil
}

// CI looks up the CI of an open pull request, as PullRequest returned it.
// It fails only once everything ended, so all failures are known.
func (c *Client) CI(ctx context.Context, token string, h store.Host, repoPath string, pr PullRequest) (CI, error) {
	base, err := repoAPI(h, repoPath)
	if err != nil {
		return CI{}, err
	}
	if h.Platform == store.PlatformGitLab {
		return c.gitlabCI(ctx, token, base, pr)
	}
	return c.githubCI(ctx, token, base, pr)
}

func (c *Client) githubCI(ctx context.Context, token, base string, pr PullRequest) (CI, error) {
	if pr.HeadSHA == "" {
		return CI{}, nil
	}
	var list struct {
		Runs []workflowRun `json:"workflow_runs"` // newest first
	}
	if err := c.do(ctx, "GET", base+"/actions/runs?per_page=100&head_sha="+url.QueryEscape(pr.HeadSHA), token, nil, &list); err != nil {
		return CI{}, err
	}
	out := CI{Key: pr.HeadSHA}
	type kind struct {
		workflow int64
		event    string
	}
	seen := map[kind]bool{}
	var failed []workflowRun
	for _, r := range list.Runs {
		// Others, such as pull_request_target, don't test the change.
		if k := (kind{r.WorkflowID, r.Event}); seen[k] || !slices.Contains([]string{"push", "pull_request", "workflow_dispatch"}, r.Event) {
			continue
		} else {
			seen[k] = true
		}
		switch {
		case r.Status == "waiting": // for a person, before a deployment
		case r.Status != "completed":
			out.State = CIPending
			return out, nil
		case r.Conclusion == "failure" || r.Conclusion == "timed_out":
			failed = append(failed, r)
		case r.Conclusion == "success":
			out.State = CIPassed
		}
	}
	for _, r := range failed {
		jobs, err := c.githubFailedJobs(ctx, token, base, r)
		if err != nil {
			return CI{}, err
		}
		for _, j := range jobs {
			// A workflow for pushes and pull requests fails twice alike.
			if !slices.ContainsFunc(out.Failed, func(o CIJob) bool { return o.Name == j.Name && o.workflowID == j.workflowID }) {
				out.Failed = append(out.Failed, j)
			}
		}
		out.State = CIFailed
	}
	return out, nil
}

func (c *Client) githubFailedJobs(ctx context.Context, token, base string, r workflowRun) ([]CIJob, error) {
	var list struct {
		Jobs []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
		} `json:"jobs"`
	}
	if err := c.do(ctx, "GET", fmt.Sprintf("%s/actions/runs/%d/jobs?filter=latest&per_page=100", base, r.ID), token, nil, &list); err != nil {
		return nil, err
	}
	var out []CIJob
	for _, j := range list.Jobs {
		if j.Conclusion == "failure" || j.Conclusion == "timed_out" {
			out = append(out, CIJob{ID: j.ID, Name: r.Name + " / " + j.Name, workflowID: r.WorkflowID})
		}
	}
	return out, nil
}

func (c *Client) gitlabCI(ctx context.Context, token, base string, pr PullRequest) (CI, error) {
	p := pr.pipeline
	if p == nil {
		return CI{}, nil
	}
	out := CI{Key: strconv.FormatInt(p.ID, 10)}
	// Right after a push it can still be the pipeline of the commit before.
	// One for the merged result has a commit of its own.
	if p.SHA != pr.HeadSHA && !strings.HasSuffix(p.Ref, "/merge") {
		out.State = CIPending
		return out, nil
	}
	switch p.Status {
	case "success":
		out.State = CIPassed
	case "failed":
		jobs, err := c.gitlabFailedJobs(ctx, token, base, p.ID)
		if err != nil {
			return CI{}, err
		}
		out.State, out.Failed = CIFailed, jobs
	case "canceled", "skipped", "manual", "scheduled":
	default:
		out.State = CIPending
	}
	return out, nil
}

func (c *Client) gitlabFailedJobs(ctx context.Context, token, base string, pipelineID int64) ([]CIJob, error) {
	var list []struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		AllowFailure bool   `json:"allow_failure"`
	}
	if err := c.do(ctx, "GET", fmt.Sprintf("%s/pipelines/%d/jobs?scope[]=failed&per_page=100", base, pipelineID), token, nil, &list); err != nil {
		return nil, err
	}
	var out []CIJob
	for _, j := range list {
		if !j.AllowFailure {
			out = append(out, CIJob{ID: j.ID, Name: j.Name})
		}
	}
	return out, nil
}

// OnlyHere returns the failed jobs that did not also fail in the last
// finished CI of branch.
func (c *Client) OnlyHere(ctx context.Context, token string, h store.Host, repoPath, branch string, failed []CIJob) ([]CIJob, error) {
	base, err := repoAPI(h, repoPath)
	if err != nil {
		return nil, err
	}
	var there []CIJob
	if h.Platform == store.PlatformGitLab {
		var list []pipeline // newest first
		if err := c.do(ctx, "GET", base+"/pipelines?order_by=id&sort=desc&per_page=20&ref="+url.QueryEscape(branch), token, nil, &list); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(list, func(p pipeline) bool { return p.Status == "success" || p.Status == "failed" })
		if i >= 0 && list[i].Status == "failed" {
			if there, err = c.gitlabFailedJobs(ctx, token, base, list[i].ID); err != nil {
				return nil, err
			}
		}
	} else {
		done := map[int64]bool{}
		for _, j := range failed {
			if done[j.workflowID] {
				continue
			}
			done[j.workflowID] = true
			var list struct {
				Runs []workflowRun `json:"workflow_runs"`
			}
			if err := c.do(ctx, "GET", fmt.Sprintf("%s/actions/workflows/%d/runs?status=completed&per_page=20&branch=%s", base, j.workflowID, url.QueryEscape(branch)), token, nil, &list); err != nil {
				return nil, err
			}
			// A pull request from branch to another one isn't the branch's CI.
			i := slices.IndexFunc(list.Runs, func(r workflowRun) bool {
				return !strings.HasPrefix(r.Event, "pull_request") && (r.Conclusion == "success" || r.Conclusion == "failure" || r.Conclusion == "timed_out")
			})
			if i < 0 || list.Runs[i].Conclusion == "success" {
				continue
			}
			jobs, err := c.githubFailedJobs(ctx, token, base, list.Runs[i])
			if err != nil {
				return nil, err
			}
			there = append(there, jobs...)
		}
	}
	var out []CIJob
	for _, j := range failed {
		if !slices.ContainsFunc(there, func(o CIJob) bool { return o.Name == j.Name && o.workflowID == j.workflowID }) {
			out = append(out, j)
		}
	}
	return out, nil
}

// Limits on a log: what is read, and what is kept of its start and end.
const (
	maxLogRead = 64 << 20
	logHead    = 32 << 10
	logTail    = 256 << 10
)

// timestamps are what GitHub puts before every line of a log.
var timestamps = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z `)

// JobLog returns the log of a failed job; the middle of a long one is left
// out. It is untrusted text and may hold secrets.
func (c *Client) JobLog(ctx context.Context, token string, h store.Host, repoPath string, job CIJob) (string, error) {
	base, err := repoAPI(h, repoPath)
	if err != nil {
		return "", err
	}
	u := fmt.Sprintf("%s/jobs/%d/trace", base, job.ID)
	if h.Platform != store.PlatformGitLab {
		u = fmt.Sprintf("%s/actions/jobs/%d/logs", base, job.ID)
	}
	resp, err := c.open(ctx, u, token)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if to := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && to != "" {
		// Logs are in a storage service, at a signed address: the token
		// must not go there.
		next, err := resp.Request.URL.Parse(to)
		if err != nil || next.Scheme != "https" && next.Host != resp.Request.URL.Host {
			return "", errors.New("hosts: the log is at an address that isn't https")
		}
		_ = resp.Body.Close()
		if resp, err = c.open(ctx, next.String(), ""); err != nil {
			// The address in the error is as good as the log.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			return "", fmt.Errorf("download the log from %s: %w", next.Host, err)
		}
		defer func() { _ = resp.Body.Close() }()
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return "", &Error{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	text, err := headAndTail(io.LimitReader(resp.Body, maxLogRead), logHead, logTail)
	if err != nil {
		return "", err
	}
	return timestamps.ReplaceAllString(text, ""), nil
}

func (c *Client) open(ctx context.Context, u, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "zenith-console")
	return c.HTTP.Do(req)
}

// headAndTail reads r and returns about its first head and last tail bytes,
// in whole lines.
func headAndTail(r io.Reader, head, tail int) (string, error) {
	start, err := io.ReadAll(io.LimitReader(r, int64(head)))
	if err != nil {
		return "", err
	}
	var end []byte
	cut := false
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		end = append(end, buf[:n]...)
		if len(end) > 2*tail {
			end, cut = append([]byte(nil), end[len(end)-tail:]...), true
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if len(end) > tail {
		end, cut = end[len(end)-tail:], true
	}
	if !cut {
		return string(start) + string(end), nil
	}
	// A line cut in half could hold half a secret, which nothing recognises.
	start = start[:bytes.LastIndexByte(start, '\n')+1]
	_, end, _ = bytes.Cut(end, []byte("\n"))
	return string(start) + "[... log cut here ...]\n" + string(end), nil
}

// JobNames lists the jobs for a comment, as Markdown.
func JobNames(jobs []CIJob) string {
	var b strings.Builder
	for i, j := range jobs {
		if i == 20 {
			fmt.Fprintf(&b, "- and %d more\n", len(jobs)-i)
			break
		}
		name := strings.Join(strings.Fields(strings.ReplaceAll(j.Name, "`", "'")), " ")
		if r := []rune(name); len(r) > 200 {
			name = string(r[:200]) + "…"
		}
		b.WriteString("- `" + cmp.Or(name, "job") + "`\n")
	}
	return b.String()
}
