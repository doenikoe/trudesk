package taskrunner

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Job describes a periodic maintenance task executed inside the server process.
type Job struct {
	Name     string
	Interval time.Duration
	Run      func(ctx context.Context) error
}

// Runner is a lightweight pure-Go in-process background task scheduler.
// Failures and panics are logged via slog without crashing the HTTP server.
type Runner struct {
	logger *slog.Logger
	jobs   []Job
	wg     sync.WaitGroup
}

// NewRunner constructs a background Runner.
func NewRunner(logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{logger: logger}
}

// Register adds a periodic Job to the runner. Jobs with non-positive intervals or nil Run are ignored.
func (r *Runner) Register(job Job) {
	if job.Run == nil || job.Interval <= 0 {
		return
	}
	r.jobs = append(r.jobs, job)
}

// RunJob executes a single job once with panic recovery and structured error logging.
func (r *Runner) RunJob(ctx context.Context, job Job) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			r.logger.Error("background job panicked", "job", job.Name, "panic", rec)
		}
	}()

	if err = job.Run(ctx); err != nil {
		r.logger.Error("background job failed", "job", job.Name, "error", err)
		return err
	}
	return nil
}

// Start launches a goroutine per registered job and returns immediately.
// Cancel ctx to trigger graceful shutdown; call Wait to block until all jobs exit.
func (r *Runner) Start(ctx context.Context) {
	for _, job := range r.jobs {
		j := job
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			ticker := time.NewTicker(j.Interval)
			defer ticker.Stop()

			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_ = r.RunJob(ctx, j)
				}
			}
		}()
	}
}

// Wait blocks until all running job goroutines have exited cleanly.
func (r *Runner) Wait() {
	r.wg.Wait()
}
