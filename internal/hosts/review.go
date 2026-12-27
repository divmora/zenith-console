package hosts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/divmora/zenith-console/internal/store"
)

// DiffComment is a comment in a thread on a pull request.
type DiffComment struct {
	ID        int64
	ReviewID  int64 // GitHub: the review it was submitted with
	InReplyTo int64 // GitHub: the thread's first comment; 0 for that one itself
	Author    string
	Path      string
	Line      int // in the new version of the file; 0 when it is on no such line
	DiffHunk  string
	Body      string
}

// maxCommentPages bounds how many comments PullComments reads.
const maxCommentPages = 10

// repoURL is the API address of the repository i is in.
func repoURL(i Issue) (string, error) {
	if i.Host.Platform == store.PlatformGitLab {
		return APIBase(i.Host) + "/projects/" + i.gitlabProject(), nil
	}
	owner, name, ok := strings.Cut(i.RepoPath, "/")
	if !ok {
		return "", errors.New("hosts: a GitHub repository is owner/name")
	}
	return APIBase(i.Host) + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name), nil
}

// PullComments returns the comments on the code of GitHub pull request pr,
// newest first, at most the last 1000. (The comments of one review can be
// asked for too, but that answer lacks their lines and threads.)
func (c *Client) PullComments(ctx context.Context, token string, pr Issue) ([]DiffComment, error) {
	base, err := repoURL(pr)
	if err != nil {
		return nil, err
	}
	const perPage = 100
	var out []DiffComment
	for page := 1; page <= maxCommentPages; page++ {
		var in []struct {
			ID        int64  `json:"id"`
			ReviewID  int64  `json:"pull_request_review_id"`
			InReplyTo int64  `json:"in_reply_to_id"`
			Path      string `json:"path"`
			Line      int    `json:"line"` // null when the comment is outdated
			Side      string `json:"side"`
			DiffHunk  string `json:"diff_hunk"`
			Body      string `json:"body"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		u := fmt.Sprintf("%s/pulls/%d/comments?sort=created&direction=desc&per_page=%d&page=%d", base, pr.Number, perPage, page)
		if err := c.do(ctx, "GET", u, token, nil, &in); err != nil {
			return nil, err
		}
		for _, x := range in {
			if x.Side == "LEFT" { // a line of the old version; the hunk shows it
				x.Line = 0
			}
			out = append(out, DiffComment{ID: x.ID, ReviewID: x.ReviewID, InReplyTo: x.InReplyTo, Author: x.User.Login,
				Path: x.Path, Line: x.Line, DiffHunk: x.DiffHunk, Body: x.Body})
		}
		if len(in) < perPage {
			break
		}
	}
	return out, nil
}

// Discussion returns the notes of a thread on GitLab merge request mr,
// oldest first, without the ones GitLab wrote itself.
func (c *Client) Discussion(ctx context.Context, token string, mr Issue, id string) ([]DiffComment, error) {
	base, err := repoURL(mr)
	if err != nil {
		return nil, err
	}
	var in struct {
		Notes []struct {
			ID     int64  `json:"id"`
			Body   string `json:"body"`
			System bool   `json:"system"`
			Author struct {
				Username string `json:"username"`
			} `json:"author"`
		} `json:"notes"`
	}
	if err := c.do(ctx, "GET", fmt.Sprintf("%s/merge_requests/%d/discussions/%s", base, mr.Number, url.PathEscape(id)), token, nil, &in); err != nil {
		return nil, err
	}
	var out []DiffComment
	for _, n := range in.Notes {
		if !n.System {
			out = append(out, DiffComment{ID: n.ID, Author: n.Author.Username, Body: n.Body})
		}
	}
	return out, nil
}

// Reply answers in a thread on pull request pr, after Sanitize. thread is
// the thread's first comment on GitHub and the discussion on GitLab.
func (c *Client) Reply(ctx context.Context, token string, pr Issue, thread, body string) error {
	base, err := repoURL(pr)
	if err != nil {
		return err
	}
	u := fmt.Sprintf("%s/pulls/%d/comments/%s/replies", base, pr.Number, url.PathEscape(thread))
	if pr.Host.Platform == store.PlatformGitLab {
		u = fmt.Sprintf("%s/merge_requests/%d/discussions/%s/notes", base, pr.Number, url.PathEscape(thread))
	}
	return c.do(ctx, "POST", u, token, map[string]string{"body": Sanitize(body)}, nil)
}

// Acknowledge puts an "eyes" reaction on a comment on pull request pr.
// inThread says whether it is in a thread on the code or in the pull
// request's conversation, which GitHub keeps apart.
func (c *Client) Acknowledge(ctx context.Context, token string, pr Issue, commentID string, inThread bool) error {
	base, err := repoURL(pr)
	if err != nil {
		return err
	}
	if pr.Host.Platform == store.PlatformGitLab {
		return c.do(ctx, "POST", fmt.Sprintf("%s/merge_requests/%d/notes/%s/award_emoji", base, pr.Number, url.PathEscape(commentID)),
			token, map[string]string{"name": "eyes"}, nil)
	}
	kind := "issues"
	if inThread {
		kind = "pulls"
	}
	return c.do(ctx, "POST", base+"/"+kind+"/comments/"+url.PathEscape(commentID)+"/reactions", token, map[string]string{"content": "eyes"}, nil)
}

// GitHubCanWrite reports whether a user may push to a GitHub repository.
func (c *Client) GitHubCanWrite(ctx context.Context, token string, h store.Host, repoPath, login string) (bool, error) {
	base, err := repoURL(Issue{Host: h, RepoPath: repoPath})
	if err != nil {
		return false, err
	}
	var p struct {
		// admin, write, read or none; maintain counts as write.
		Permission string `json:"permission"`
	}
	err = c.do(ctx, "GET", base+"/collaborators/"+url.PathEscape(login)+"/permission", token, nil, &p)
	var he *Error
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return false, nil
	}
	return p.Permission == "admin" || p.Permission == "write", err
}

// GitLabBot reports whether a GitLab user is a bot (a project or group
// access token, a service account).
func (c *Client) GitLabBot(ctx context.Context, token string, h store.Host, userID int64) (bool, error) {
	var u struct {
		Bot bool `json:"bot"`
	}
	err := c.do(ctx, "GET", APIBase(h)+"/users/"+strconv.FormatInt(userID, 10), token, nil, &u)
	return u.Bot, err
}
