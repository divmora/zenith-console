package tasks

import (
	"context"
	"regexp"
	"strconv"

	"github.com/divmora/zenith-console/internal/models"
	"github.com/divmora/zenith-console/internal/store"
)

// maxReviewTokens is what zenith's reviews of one run may use together
// (zenith's default).
const maxReviewTokens = 500_000

// review is how zenith reviews the change of a run. The zero value leaves it
// to zenith, for runs without one and for images that don't know the review.
type review struct {
	applies bool   // the run ends with a review, unless it is off
	off     bool   // admins turned it off
	model   string // the reviewer's spec; "" = the run's own model
}

// review reads how the change of this run is reviewed, and adds what the
// reviewing model needs to model.
func (r *Runner) review(ctx context.Context, t store.Task, model *models.Resolved) (review, error) {
	planning := t.ResumeAction == store.ResumeFeedback || t.ResumeAction == "" && t.ApprovePlan
	if t.Kind != "" && t.Kind != store.KindRevise || planning {
		return review{}, nil
	}
	v := review{applies: true}
	if r.Models == nil {
		return v, nil
	}
	c, err := r.Models.Review(ctx)
	if err != nil {
		return review{}, err
	}
	v.off = c.Off
	if c.Off || c.Model == "" {
		return v, nil
	}
	if v.model, err = r.Models.AddReviewer(ctx, model, c.Model); err != nil {
		return review{}, err
	}
	if v.model == "" {
		r.Log.Warn("the task's own model reviews the change: the review model is gone, or needs other settings for a provider that the task uses", "task", t.ID, "review_model", c.Model)
	}
	return v, nil
}

// args are zenith's flags for the review. maxTokens is what the whole run may
// use (0 = no limit): zenith limits the agent and the review separately, so
// it is divided between them, and agent is the agent's part.
func (v review) args(maxTokens int64) (agent int64, args []string) {
	switch {
	case !v.applies:
		return maxTokens, nil
	case v.off:
		return maxTokens, []string{"--no-review"}
	}
	if v.model != "" {
		args = append(args, "--review-model", v.model)
	}
	if maxTokens > 0 {
		part := max(min(maxTokens/4, maxReviewTokens), 1)
		args = append(args, "--max-review-tokens", strconv.FormatInt(part, 10))
		maxTokens = max(maxTokens-part, 1)
	}
	return maxTokens, args
}

var reviewFlagRefused = regexp.MustCompile(`flag provided but not defined: -(no-review|review-model|max-review-tokens)\b`)

// refusesReviewFlags reports whether zenith stopped because it is older than
// 0.5.0, which brought the review. It then did nothing else.
func refusesReviewFlags(logs string) bool { return reviewFlagRefused.MatchString(logs) }
