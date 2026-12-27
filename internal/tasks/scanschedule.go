package tasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/divmora/zenith-console/internal/store"
)

const (
	// maxScanFindings is how many new findings end a scan (zenith's default).
	maxScanFindings = 20
	// areaCheckTimeout bounds asking the code host what changed.
	areaCheckTimeout = 2 * time.Minute
)

// Why a scan schedule starts nothing.
var (
	ErrUnchanged = errors.New("nothing has changed since the last scan of each area")
	ErrNoArea    = errors.New("the branch has none of the schedule's areas")
)

// covered reports whether a scan got through its area, so the area needs no
// other scan until it changes. One that stopped at a limit did when it had
// its full limit and found nothing: the next one would end the same way.
func covered(status string, found int, fullLimit bool) bool {
	switch status {
	case store.TaskDone:
		return found < maxScanFindings
	case store.TaskBudgetExceeded:
		return found == 0 && fullLimit
	}
	return false
}

// Areas lists the persona and area pairs that scan schedule s goes through,
// in its order, with the last scan of each from scans.
func Areas(s store.Schedule, scans []store.AreaScan) []store.AreaScan {
	orAll := func(l []string) []string {
		if len(l) == 0 {
			return []string{""}
		}
		return l
	}
	var out []store.AreaScan
	for _, persona := range orAll(s.Personas) {
		for _, area := range orAll(s.Areas) {
			a := store.AreaScan{ScheduleID: s.ID, Persona: persona, Area: area}
			if i := slices.IndexFunc(scans, func(x store.AreaScan) bool {
				return x.ScheduleID == s.ID && x.Persona == persona && x.Area == area
			}); i >= 0 {
				a = scans[i]
			}
			out = append(out, a)
		}
	}
	return out
}

// nextArea picks what s scans now: the pair whose last scan is the longest
// ago, leaving out areas without a change since then. With force it takes
// the first one even so, when all are unchanged.
func (r *Runner) nextArea(ctx context.Context, s store.Schedule, repo store.Repo, force bool) (store.AreaScan, error) {
	scans, err := r.Store.ListAreaScans(ctx, s.ID)
	if err != nil {
		return store.AreaScan{}, err
	}
	turns := Areas(s, scans)
	slices.SortStableFunc(turns, func(a, b store.AreaScan) int {
		switch {
		case a.StartedAt == nil && b.StartedAt == nil:
			return 0
		case a.StartedAt == nil:
			return -1
		case b.StartedAt == nil:
			return 1
		}
		return a.StartedAt.Compare(*b.StartedAt)
	})

	hctx, cancel := context.WithTimeout(ctx, areaCheckTimeout)
	defer cancel()
	commits := map[string]string{} // by area
	var unchanged []store.AreaScan
	for _, a := range turns {
		commit, asked := commits[a.Area]
		if !asked {
			if commit, err = r.lastCommit(hctx, repo, a.Area); err != nil {
				// Scan without knowing: the clone has the final word on
				// whether the repository can be read.
				r.Log.Warn("ask the code host what changed since the last scan", "schedule", s.Name, "error", err)
				a.State = ""
				return a, nil
			}
			commits[a.Area] = commit
		}
		if a.Missing = commit == ""; !a.Missing {
			state := scanState(commit, s)
			if !a.Covered || a.State != state {
				a.State = state
				return a, nil
			}
			unchanged = append(unchanged, a)
		}
		if err := r.Store.SkipArea(ctx, a); err != nil {
			return store.AreaScan{}, err
		}
	}
	switch {
	case len(unchanged) == 0:
		return store.AreaScan{}, ErrNoArea
	case force:
		return unchanged[0], nil
	}
	return store.AreaScan{}, ErrUnchanged
}

func (r *Runner) lastCommit(ctx context.Context, repo store.Repo, area string) (string, error) {
	g, err := r.target(ctx, store.Task{HostID: repo.HostID, RepoPath: repo.Path})
	if err != nil {
		return "", err
	}
	sha, err := r.hostClient().LastCommit(ctx, g.token, g.host, repo.Path, repo.DefaultBranch, area)
	if err != nil {
		return "", fmt.Errorf("%s", redactToken(err.Error(), g))
	}
	return sha, nil
}

// scanState names what a scan of an area looks at and how: with another
// model or other instructions, a scan of the same commit can find more.
func scanState(commit string, s store.Schedule) string {
	h := sha256.Sum256([]byte(commit + "\x00" + s.Model + "\x00" + s.Prompt))
	return hex.EncodeToString(h[:])
}

// scanPrompt is the task of a scan of area; "" leaves it to zenith.
func scanPrompt(area, text string) string {
	if area == "" {
		return text
	}
	return strings.TrimSpace(fmt.Sprintf("Scan only %s: report problems in the code there. Read other code when you need it to confirm a problem.\n\n%s", area, text))
}
