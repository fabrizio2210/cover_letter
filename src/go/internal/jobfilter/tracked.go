package jobfilter

import (
	"sort"

	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
)

// DefaultMaxTrackedJobs is the upper bound on jobs persisted in a job-alert
// snapshot or tracked per alert evaluation.
const DefaultMaxTrackedJobs = 500

// SortAndCapTrackedJobs sorts tracked jobs by weighted score descending and
// job ID ascending, then truncates the result to limit. A non-positive limit
// falls back to DefaultMaxTrackedJobs.
func SortAndCapTrackedJobs(jobs []*common.JobAlertTrackedJob, limit int) []*common.JobAlertTrackedJob {
	if limit <= 0 {
		limit = DefaultMaxTrackedJobs
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].GetWeightedScore() == jobs[j].GetWeightedScore() {
			return jobs[i].GetJobId() < jobs[j].GetJobId()
		}
		return jobs[i].GetWeightedScore() > jobs[j].GetWeightedScore()
	})
	if len(jobs) > limit {
		return jobs[:limit]
	}
	return jobs
}
