package main

import (
	"sort"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
)

type Evaluation struct {
	Current     []*common.JobAlertTrackedJob
	NewJobs     []*common.JobAlertTrackedJob
	RetiredJobs []*common.JobAlertTrackedJob
}

func EvaluateAlert(
	filter jobfilter.Filter,
	previous []*common.JobAlertTrackedJob,
	globalJobs map[string]bson.M,
	userScores []bson.M,
	maxTrackedJobs int,
) Evaluation {
	scoreByJobID := jobfilter.BestScoresByJobID(userScores, filter.IdentityID)

	currentByID := map[string]*common.JobAlertTrackedJob{}
	for _, job := range globalJobs {
		jobID := jobfilter.StringValue(job["id"])
		if jobID == "" {
			continue
		}
		scoreDoc := scoreByJobID[jobID]
		if !jobfilter.Match(job, scoreDoc, filter) {
			continue
		}
		currentByID[jobID] = buildTrackedJob(jobID, job, scoreDoc)
	}

	previousByID := map[string]*common.JobAlertTrackedJob{}
	for _, job := range previous {
		if job == nil || job.GetJobId() == "" {
			continue
		}
		previousByID[job.GetJobId()] = job
	}

	newJobs := []*common.JobAlertTrackedJob{}
	for id, current := range currentByID {
		if !current.GetIsOpen() {
			continue
		}
		if _, existed := previousByID[id]; !existed {
			newJobs = append(newJobs, current)
		}
	}

	retired := []*common.JobAlertTrackedJob{}
	for id, previousJob := range previousByID {
		if !previousJob.GetIsOpen() {
			continue
		}
		job, exists := globalJobs[id]
		if !exists || jobfilter.IsClosed(job) {
			retired = append(retired, previousJob)
		}
	}

	current := make([]*common.JobAlertTrackedJob, 0, len(currentByID))
	for _, job := range currentByID {
		current = append(current, job)
	}
	current = jobfilter.SortAndCapTrackedJobs(current, maxTrackedJobs)
	cappedCurrentIDs := make(map[string]struct{}, len(current))
	for _, job := range current {
		cappedCurrentIDs[job.GetJobId()] = struct{}{}
	}
	cappedNewJobs := make([]*common.JobAlertTrackedJob, 0, len(newJobs))
	for _, job := range newJobs {
		if _, ok := cappedCurrentIDs[job.GetJobId()]; ok {
			cappedNewJobs = append(cappedNewJobs, job)
		}
	}
	newJobs = cappedNewJobs
	sortTrackedJobs(newJobs)
	sortTrackedJobs(retired)

	return Evaluation{
		Current:     current,
		NewJobs:     newJobs,
		RetiredJobs: retired,
	}
}

func buildTrackedJob(jobID string, job bson.M, score bson.M) *common.JobAlertTrackedJob {
	return &common.JobAlertTrackedJob{
		JobId:         jobID,
		Title:         jobfilter.StringValue(job["title"]),
		CompanyName:   jobfilter.CompanyName(job),
		Location:      jobfilter.StringValue(job["location"]),
		SourceUrl:     jobfilter.StringValue(job["source_url"]),
		WeightedScore: jobfilter.ScoreWeightedValue(score),
		IsOpen:        !jobfilter.IsClosed(job),
	}
}

func sortTrackedJobs(jobs []*common.JobAlertTrackedJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].GetWeightedScore() == jobs[j].GetWeightedScore() {
			return jobs[i].GetJobId() < jobs[j].GetJobId()
		}
		return jobs[i].GetWeightedScore() > jobs[j].GetWeightedScore()
	})
}
