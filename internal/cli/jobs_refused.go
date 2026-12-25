package cli

import (
	"github.com/4r04x4t/YT2Aorg/internal/core/app"
	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// heldUpload is the part of an outputLine about the upload whose spam verdict holds
// the queue.
type heldUpload struct {
	// Job is what `yt2aorg jobs retry` and `jobs cancel` take.
	Job        string `json:"job"`
	Identifier string `json:"identifier,omitempty"`
	Title      string `json:"title,omitempty"`
	// Detail is what archive.org answered. Its staff wants to see it.
	Detail string `json:"detail,omitempty"`
}

func heldBy(job domain.Job) *heldUpload {
	if job.ID == "" {
		return nil
	}
	return &heldUpload{
		Job: job.ID, Identifier: job.Identifier, Title: sanitize(job.Options.Title), Detail: sanitize(job.ErrorMessage),
	}
}

// refusedJobs prints the videos of the list that archive.org has refused, and returns
// their results.
func (o runOutput) refusedJobs(jobs []domain.Job) []app.Result {
	results := make([]app.Result, 0, len(jobs))
	for _, job := range jobs {
		result := app.RefusedResult(job)
		o.result(result, &job)
		results = append(results, result)
	}
	return results
}
