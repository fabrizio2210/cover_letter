package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/alerttime"
	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type RetirementPublisher interface {
	Publish(ctx context.Context, event *common.JobRetireEvent) error
}

type Worker struct {
	cfg         Config
	repo        Repository
	emails      emailqueue.Queue
	retirements RetirementPublisher
	log         *slog.Logger
	now         func() time.Time
}

func NewWorker(
	cfg Config,
	repo Repository,
	emails emailqueue.Queue,
	retirements RetirementPublisher,
	logger *slog.Logger,
) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		cfg:         cfg,
		repo:        repo,
		emails:      emails,
		retirements: retirements,
		log:         logger,
		now:         func() time.Time { return time.Now().UTC() },
	}
}

func (w *Worker) Run(ctx context.Context) error {
	if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
		w.log.Warn("alert evaluation tick failed", "error", err.Error())
	}
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
				w.log.Warn("alert evaluation tick failed", "error", err.Error())
			}
		}
	}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	now := w.now().UTC()
	databases, err := w.repo.ListUserDatabases(ctx)
	if err != nil {
		return fmt.Errorf("list user databases: %w", err)
	}
	globalJobs, err := w.repo.LoadGlobalJobs(ctx)
	if err != nil {
		return fmt.Errorf("load global jobs: %w", err)
	}
	sort.Slice(databases, func(i, j int) bool { return databases[i].Name < databases[j].Name })

	retirementChecks := map[string]*common.JobRetireEvent{}
	var tickErrors []error
	for _, database := range databases {
		if err := ctx.Err(); err != nil {
			return err
		}
		dueAlerts, err := w.repo.ListDueAlerts(ctx, database.Name, now)
		if err != nil {
			w.log.Warn("failed to list due alerts", "database", database.Name, "error", err.Error())
			tickErrors = append(tickErrors, fmt.Errorf("list due alerts for %s: %w", database.Name, err))
			continue
		}
		if len(dueAlerts) == 0 {
			continue
		}
		userScores, err := w.repo.LoadUserScores(ctx, database.Name)
		if err != nil {
			w.log.Warn("failed to load user scores", "database", database.Name, "error", err.Error())
			tickErrors = append(tickErrors, fmt.Errorf("load user scores for %s: %w", database.Name, err))
			continue
		}
		email, verified, err := w.repo.LoadUserSettings(ctx, database.Name)
		if err != nil {
			w.log.Warn("failed to load user settings", "database", database.Name, "error", err.Error())
			tickErrors = append(tickErrors, fmt.Errorf("load user settings for %s: %w", database.Name, err))
			continue
		}

		for _, alert := range dueAlerts {
			if err := w.processAlert(ctx, database, alert, globalJobs, userScores, email, verified, now, retirementChecks); err != nil {
				w.log.Warn("failed to evaluate alert", "database", database.Name, "alert_id", alert.GetId(), "error", err.Error())
				tickErrors = append(tickErrors, fmt.Errorf("evaluate alert %s for %s: %w", alert.GetId(), database.Name, err))
			}
		}
	}

	if w.cfg.EnqueueRetirementChecks && w.retirements != nil {
		jobIDs := make([]string, 0, len(retirementChecks))
		for jobID := range retirementChecks {
			jobIDs = append(jobIDs, jobID)
		}
		sort.Strings(jobIDs)
		for _, jobID := range jobIDs {
			if err := w.retirements.Publish(ctx, retirementChecks[jobID]); err != nil {
				w.log.Warn("failed to enqueue retirement check", "job_id", jobID, "error", err.Error())
				tickErrors = append(tickErrors, fmt.Errorf("enqueue retirement check for %s: %w", jobID, err))
			}
		}
	}
	return errors.Join(tickErrors...)
}

func (w *Worker) processAlert(
	ctx context.Context,
	database UserDatabase,
	alert *common.JobAlert,
	globalJobs map[string]bson.M,
	userScores []bson.M,
	email string,
	verified bool,
	now time.Time,
	retirementChecks map[string]*common.JobRetireEvent,
) error {
	snapshot, err := w.repo.LoadSnapshot(ctx, database.Name, alert.GetId())
	if err != nil {
		return fmt.Errorf("load snapshot: %w", err)
	}
	previous := []*common.JobAlertTrackedJob{}
	if snapshot != nil {
		previous = snapshot.GetTrackedJobs()
	}

	addRetirementChecks := func(jobs []*common.JobAlertTrackedJob) {
		if !w.cfg.EnqueueRetirementChecks {
			return
		}
		identityID := alert.GetFilter().GetIdentityId()
		for _, job := range jobs {
			if job == nil || job.GetJobId() == "" || !job.GetIsOpen() {
				continue
			}
			if _, exists := retirementChecks[job.GetJobId()]; exists {
				continue
			}
			retirementChecks[job.GetJobId()] = &common.JobRetireEvent{
				RunId:      fmt.Sprintf("job-alerts-%d", now.Unix()),
				WorkflowId: "job_alerts",
				IdentityId: identityID,
				JobId:      job.GetJobId(),
				EmittedAt:  timestamppb.New(now),
				UserId:     database.UserID,
			}
		}
	}

	if !verified || email == "" {
		addRetirementChecks(previous)
		w.log.Info("skipping alert delivery until email is verified",
			"database", database.Name,
			"alert_id", alert.GetId(),
		)
		return nil
	}

	filter := jobfilter.FromProto(alert.GetFilter())
	if err := filter.Validate(); err != nil {
		return fmt.Errorf("invalid stored filter: %w", err)
	}
	evaluation := EvaluateAlert(filter, previous, globalJobs, userScores)
	addRetirementChecks(evaluation.Current)

	nextRun, err := alerttime.NextRun(now, alert.GetCadence(), w.cfg.DigestHourUTC, w.cfg.WeeklyDayUTC)
	if err != nil {
		return fmt.Errorf("compute next run: %w", err)
	}
	nowTimestamp := timestamppb.New(now)
	sets := bson.M{
		"tracked_job_count": int32(len(evaluation.Current)),
		"last_checked_at":   nowTimestamp,
		"next_run_at":       timestamppb.New(nextRun),
	}
	hasChanges := len(evaluation.NewJobs) > 0 || len(evaluation.RetiredJobs) > 0
	if hasChanges {
		subject, htmlBody, textBody, err := RenderDigest(
			w.cfg.AppBaseURL,
			alert,
			evaluation,
			now,
			w.cfg.MaxEmailItems,
		)
		if err != nil {
			return fmt.Errorf("render digest: %w", err)
		}
		envelope := emailqueue.EmailEnvelope{
			ID:      fmt.Sprintf("%s-%d", alert.GetId(), now.UnixNano()),
			Type:    "job_notification",
			To:      email,
			Subject: subject,
			HTML:    htmlBody,
			Text:    textBody,
		}
		if err := w.emails.Enqueue(ctx, envelope); err != nil {
			return fmt.Errorf("enqueue digest: %w", err)
		}
		sets["last_notified_at"] = nowTimestamp
	}
	nextSnapshot := &common.JobAlertSnapshot{
		AlertId:     alert.GetId(),
		TrackedJobs: evaluation.Current,
		UpdatedAt:   nowTimestamp,
	}
	if err := w.repo.SaveEvaluation(ctx, database.Name, alert.GetId(), nextSnapshot, sets); err != nil {
		return fmt.Errorf("save evaluation: %w", err)
	}
	w.log.Info("evaluated alert",
		"database", database.Name,
		"alert_id", alert.GetId(),
		"new_jobs", len(evaluation.NewJobs),
		"retired_jobs", len(evaluation.RetiredJobs),
		"notified", hasChanges,
	)
	return nil
}
