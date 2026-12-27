// Package hosts talks to code host APIs (GitHub and GitLab) for what the
// console itself does there: commenting, checking who may start a task, and
// following pull requests and their CI. Pushing and pull requests stay with `zenith publish`.
package hosts

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

// APIBase is the host's REST API base URL.
func APIBase(h store.Host) string {
	if h.APIURL != "" {
		return strings.TrimRight(h.APIURL, "/")
	}
	base := strings.TrimRight(h.BaseURL, "/")
	if h.Platform == store.PlatformGitLab {
		return base + "/api/v4"
	}
	if u, err := url.Parse(base); err == nil && u.Host == "github.com" {
		return "https://api.github.com"
	}
	return base + "/api/v3"
}

// Client calls code host APIs.
type Client struct {
	HTTP *http.Client
}

// New returns a client with timeouts that never follows redirects (the
// token must not go anywhere else).
func New() *Client {
	return &Client{HTTP: &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// maxAnswer bounds an API answer: a list of workflow runs takes megabytes.
const maxAnswer = 16 << 20

// Error is a failed API call.
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string { return fmt.Sprintf("code host API: HTTP %d: %s", e.Status, e.Body) }

func (c *Client) do(ctx context.Context, method, u, token string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "zenith-console")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &Error{Status: resp.StatusCode, Body: msg}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// Issue names an issue on a host.
type Issue struct {
	Host      store.Host
	RepoPath  string // owner/name or group/project
	ProjectID string // GitLab's numeric project ID ("" = use the path)
	Number    int    // GitHub number, GitLab iid
	// PullRequest: it is a pull request (GitLab: merge request), not an issue.
	PullRequest bool
}

func (i Issue) gitlabProject() string {
	if i.ProjectID != "" {
		return i.ProjectID
	}
	return url.PathEscape(i.RepoPath)
}

// Comment posts body on the issue or pull request, after Sanitize: no mentions, no GitLab
// quick actions (the text is partly the agent's).
func (c *Client) Comment(ctx context.Context, token string, i Issue, body string) error {
	body = Sanitize(body)
	base := APIBase(i.Host)
	if i.Host.Platform == store.PlatformGitLab {
		kind := "/issues/"
		if i.PullRequest {
			kind = "/merge_requests/"
		}
		return c.do(ctx, "POST", base+"/projects/"+i.gitlabProject()+kind+strconv.Itoa(i.Number)+"/notes", token, map[string]string{"body": body}, nil)
	}
	owner, name, ok := strings.Cut(i.RepoPath, "/")
	if !ok {
		return errors.New("hosts: a GitHub repository is owner/name")
	}
	return c.do(ctx, "POST", base+"/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name)+"/issues/"+strconv.Itoa(i.Number)+"/comments",
		token, map[string]string{"body": body}, nil)
}

// LastCommit is the newest commit on branch that changed path ("" = any
// file), or "" when the branch never had that path.
func (c *Client) LastCommit(ctx context.Context, token string, h store.Host, repoPath, branch, path string) (string, error) {
	base, err := repoAPI(h, repoPath)
	if err != nil {
		return "", err
	}
	q := url.Values{"per_page": {"1"}}
	if path != "" {
		q.Set("path", path)
	}
	u := base + "/commits?"
	if h.Platform == store.PlatformGitLab {
		q.Set("ref_name", branch)
		u = base + "/repository/commits?"
	} else {
		q.Set("sha", branch)
	}
	var list []struct {
		SHA string `json:"sha"` // GitHub
		ID  string `json:"id"`  // GitLab
	}
	if err := c.do(ctx, "GET", u+q.Encode(), token, nil, &list); err != nil || len(list) == 0 {
		return "", err
	}
	sha := cmp.Or(list[0].SHA, list[0].ID)
	if sha == "" {
		return "", errors.New("hosts: the answer names no commit")
	}
	return sha, nil
}

// GitLab access levels.
const GitLabDeveloper = 30

// GitLabAccess returns a user's access level in a GitLab project (0 when
// they are not a member).
func (c *Client) GitLabAccess(ctx context.Context, token string, h store.Host, projectID string, userID int64) (int, error) {
	var m struct {
		AccessLevel int `json:"access_level"`
	}
	err := c.do(ctx, "GET", APIBase(h)+"/projects/"+url.PathEscape(projectID)+"/members/all/"+strconv.FormatInt(userID, 10), token, nil, &m)
	var he *Error
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return 0, nil
	}
	return m.AccessLevel, err
}

// PullRequest is the state of a pull request (GitLab: merge request).
type PullRequest struct {
	State    string // store.PROpen, PRMerged or PRClosed
	MergedAt time.Time
	HeadSHA  string
	pipeline *pipeline // GitLab: the newest one
}

// PullRequest looks up pull request number of the repository.
func (c *Client) PullRequest(ctx context.Context, token string, h store.Host, repoPath string, number int) (PullRequest, error) {
	u := APIBase(h) + "/projects/" + url.PathEscape(repoPath) + "/merge_requests/" + strconv.Itoa(number)
	if h.Platform != store.PlatformGitLab {
		owner, name, ok := strings.Cut(repoPath, "/")
		if !ok {
			return PullRequest{}, errors.New("hosts: a GitHub repository is owner/name")
		}
		u = APIBase(h) + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/pulls/" + strconv.Itoa(number)
	}
	var p struct {
		State    string     `json:"state"` // GitHub: open, closed; GitLab: opened, locked, closed, merged
		MergedAt *time.Time `json:"merged_at"`
		Head     struct {
			SHA string `json:"sha"`
		} `json:"head"` // GitHub
		SHA          string    `json:"sha"` // GitLab
		HeadPipeline *pipeline `json:"head_pipeline"`
	}
	if err := c.do(ctx, "GET", u, token, nil, &p); err != nil {
		return PullRequest{}, err
	}
	switch {
	case p.MergedAt != nil:
		return PullRequest{State: store.PRMerged, MergedAt: *p.MergedAt}, nil
	case p.State == "merged":
		return PullRequest{State: store.PRMerged}, nil
	case p.State == "closed":
		return PullRequest{State: store.PRClosed}, nil
	case p.State == "":
		return PullRequest{}, errors.New("hosts: the answer names no pull request state")
	}
	return PullRequest{State: store.PROpen, HeadSHA: cmp.Or(p.Head.SHA, p.SHA), pipeline: p.HeadPipeline}, nil
}
