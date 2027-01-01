package app

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type RunStats struct {
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	DurationMS  int64     `json:"duration_ms"`
	From        string    `json:"from"`
	Through     string    `json:"through"`
	Source      int       `json:"source_appointments"`
	Create      int       `json:"create"`
	Update      int       `json:"update"`
	Delete      int       `json:"delete"`
	Unchanged   int       `json:"unchanged"`
	Error       string    `json:"error,omitempty"`
}

func magisterClient(c *Config) *Magister {
	client := newHTTPClient(c.HTTPTimeout)
	return &Magister{BaseURL: c.SchoolURL, PersonID: c.PersonID, Client: client, ChunkDays: c.ChunkDays, Tokens: &TokenStore{Path: c.path(c.MagisterTokens), Endpoint: "https://accounts.magister.net/connect/token", Client: client}}
}

func synchronize(ctx context.Context, c *Config, source *Magister, calendar CalendarProvider, logger *slog.Logger) (stats RunStats, err error) {
	stats.StartedAt = time.Now().UTC()
	defer func() {
		stats.CompletedAt = time.Now().UTC()
		stats.DurationMS = stats.CompletedAt.Sub(stats.StartedAt).Milliseconds()
		if err != nil {
			stats.Status = "failed"
			stats.Error = err.Error()
		}
		if stateErr := saveJSON(filepath.Join(c.path(c.StateDir), "last-run.json"), stats); stateErr != nil {
			logger.Error("could not write last-run status", "error", stateErr)
			if err == nil {
				err = stateErr
			}
		}
		if err == nil && stats.Status == "success" {
			if stateErr := saveJSON(filepath.Join(c.path(c.StateDir), "last-success.json"), stats); stateErr != nil {
				err = stateErr
			}
		}
	}()
	from, to := dateRange(c, time.Now())
	stats.From, stats.Through = from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02")
	logger.Info("fetching timetable", "from", stats.From, "through", stats.Through)
	appointments, err := source.Fetch(ctx, from, to)
	if err != nil {
		return stats, err
	}
	stats.Source = len(appointments)
	owner := ownerKey(c.SchoolURL, c.PersonID)
	existing, err := calendar.List(ctx, from, to)
	if err != nil {
		return stats, err
	}
	plan, err := buildPlan(appointments, existing, planOptions{
		owner: owner, from: from, to: to, location: c.location, allowEmpty: c.AllowEmpty, logger: logger,
	})
	if err != nil {
		return stats, err
	}
	stats.Create, stats.Update, stats.Delete, stats.Unchanged = len(plan.Create), len(plan.Update), len(plan.Delete), plan.Unchanged
	logger.Info("reconciliation planned", "source", stats.Source, "create", stats.Create, "update", stats.Update, "delete", stats.Delete, "unchanged", stats.Unchanged)
	if err = applyPlan(ctx, calendar, plan, logger, c.location); err != nil {
		return stats, err
	}
	stats.Status = "success"
	return stats, nil
}

func runSync(ctx context.Context, c *Config, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, c.RunTimeout)
	defer cancel()
	ctx = context.WithValue(ctx, retryContextKey{}, c.Retry)
	google, err := newGoogle(c, newHTTPClient(c.HTTPTimeout))
	if err != nil {
		return err
	}
	stats, err := synchronize(ctx, c, magisterClient(c), google, logger)
	if err != nil {
		return err
	}
	logger.Info("sync completed", "status", stats.Status, "duration_ms", stats.DurationMS, "create", stats.Create, "update", stats.Update, "delete", stats.Delete, "unchanged", stats.Unchanged)
	return nil
}

// Main loads config.json from the working directory, syncs once, and exits.
func Main() int {
	c, err := loadConfig("config.json")
	if err != nil {
		logStartupError("configuration error", err)
		return 2
	}
	logger, closeLogs, err := newLogging(c)
	if err != nil {
		logStartupError("could not initialize local logging", err)
		return 2
	}
	defer closeLogs()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	logger.Info("job started")
	err = runSync(ctx, c, logger)
	if err != nil {
		logger.Error("job failed", "error", err)
		if ctx.Err() != nil {
			return 130
		}
		return 1
	}
	return 0
}
