package collector

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

var (
	ErrBackfillUnsupported = errors.New("gateway adapter does not support historical 5m backfill")
	ErrBackfillInProgress  = errors.New("historical backfill is already running")
)

// BackfillOptions configures a single-flight, throttled historical backfill into telemetry_5m.
type BackfillOptions struct {
	Days         int  `json:"days"`
	ChunkMinutes int  `json:"chunk_minutes"`
	SleepMs      int  `json:"sleep_ms"`
	PurgeUnknown bool `json:"purge_unknown"`
}

// BackfillStatus reports real-time progress of the active or most recent historical backfill.
type BackfillStatus struct {
	Supported         bool       `json:"supported"`
	Running           bool       `json:"running"`
	Days              int        `json:"days,omitempty"`
	ChunkMinutes      int        `json:"chunk_minutes,omitempty"`
	SleepMs           int        `json:"sleep_ms,omitempty"`
	TotalChunks       int        `json:"total_chunks"`
	CompletedChunks   int        `json:"completed_chunks"`
	RowsWritten       int64      `json:"rows_written"`
	PurgedUnknownRows int64      `json:"purged_unknown_rows"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	CurrentFrom       *time.Time `json:"current_from,omitempty"`
	CurrentTo         *time.Time `json:"current_to,omitempty"`
	LastError         string     `json:"last_error,omitempty"`
}

func normalizeBackfillOptions(opts BackfillOptions) BackfillOptions {
	if opts.Days <= 0 {
		opts.Days = 14
	}
	if opts.Days > 30 {
		opts.Days = 30
	}
	if opts.ChunkMinutes <= 0 {
		opts.ChunkMinutes = 30
	}
	if opts.ChunkMinutes < 5 {
		opts.ChunkMinutes = 5
	}
	if opts.ChunkMinutes > 60 {
		opts.ChunkMinutes = 60
	}
	// Align ChunkMinutes to a multiple of 5 so chunk boundaries always land cleanly on 5m slots.
	opts.ChunkMinutes = (opts.ChunkMinutes / 5) * 5
	if opts.ChunkMinutes < 5 {
		opts.ChunkMinutes = 5
	}
	if opts.SleepMs <= 0 {
		opts.SleepMs = 150
	}
	if opts.SleepMs < 50 {
		opts.SleepMs = 50
	}
	if opts.SleepMs > 2000 {
		opts.SleepMs = 2000
	}
	return opts
}

// BackfillStatus returns a snapshot of the current or most recent historical backfill.
func (r *Runner) BackfillStatus() BackfillStatus {
	_, supported := r.gateway.(ports.HistoricalBackfillAdapter)
	r.backfillMu.Lock()
	defer r.backfillMu.Unlock()
	st := r.backfillState
	st.Supported = supported
	return st
}

// StartBackfill launches a single-flight, throttled historical 5m-bucket backfill
// from the read-only gateway replica into telemetry_5m (never replaying alerts or notifications).
func (r *Runner) StartBackfill(opts BackfillOptions) (BackfillStatus, error) {
	backfiller, ok := r.gateway.(ports.HistoricalBackfillAdapter)
	if !ok {
		return BackfillStatus{Supported: false}, ErrBackfillUnsupported
	}
	opts = normalizeBackfillOptions(opts)

	now := time.Now().UTC()
	end := now.Truncate(5 * time.Minute)
	start := end.AddDate(0, 0, -opts.Days)
	chunkDur := time.Duration(opts.ChunkMinutes) * time.Minute

	type chunk struct{ from, to time.Time }
	var chunks []chunk
	// Newest-first so recent 24h/7d/14d ranges populate immediately.
	for cursor := end; cursor.After(start); {
		prev := cursor.Add(-chunkDur)
		if prev.Before(start) {
			prev = start
		}
		chunks = append(chunks, chunk{from: prev, to: cursor})
		cursor = prev
	}

	r.backfillMu.Lock()
	if r.backfillState.Running {
		st := r.backfillState
		st.Supported = true
		r.backfillMu.Unlock()
		return st, ErrBackfillInProgress
	}
	startedAt := now
	r.backfillState = BackfillStatus{
		Supported:       true,
		Running:         true,
		Days:            opts.Days,
		ChunkMinutes:    opts.ChunkMinutes,
		SleepMs:         opts.SleepMs,
		TotalChunks:     len(chunks),
		CompletedChunks: 0,
		StartedAt:       &startedAt,
	}
	st := r.backfillState
	r.backfillMu.Unlock()

	r.mu.RLock()
	baseCtx := r.runCtx
	r.mu.RUnlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	go func() {
		defer func() {
			fin := time.Now().UTC()
			r.backfillMu.Lock()
			r.backfillState.Running = false
			r.backfillState.FinishedAt = &fin
			r.backfillMu.Unlock()
			r.broadcast("tick")
		}()

		if opts.PurgeUnknown {
			if purger, ok := r.store.(ports.ModelTrafficPurger); ok {
				if purged, err := purger.PurgeModelTraffic(baseCtx, r.gateway.ID(), "unknown"); err != nil {
					r.logger.Warn("backfill purge unknown model traffic failed", "err", err)
				} else {
					r.backfillMu.Lock()
					r.backfillState.PurgedUnknownRows = purged
					r.backfillMu.Unlock()
					r.logger.Info("backfill purged legacy unknown model rows", "rows", purged)
				}
			}
		}

		sleepDur := time.Duration(opts.SleepMs) * time.Millisecond
		for idx, ch := range chunks {
			if baseCtx.Err() != nil {
				r.setBackfillError(baseCtx.Err().Error())
				return
			}
			f, t := ch.from, ch.to
			r.backfillMu.Lock()
			r.backfillState.CurrentFrom = &f
			r.backfillState.CurrentTo = &t
			r.backfillMu.Unlock()

			var buckets []domain.TrafficBucket
			var err error
			for attempt := 0; attempt < 2; attempt++ {
				buckets, err = backfiller.TrafficBackfill5m(baseCtx, domain.Window{From: f, To: t})
				if err == nil {
					break
				}
				if baseCtx.Err() != nil {
					r.setBackfillError(baseCtx.Err().Error())
					return
				}
				if attempt == 0 {
					r.logger.Warn("backfill chunk transient error, retrying once", "from", f, "to", t, "err", err)
					select {
					case <-baseCtx.Done():
						r.setBackfillError(baseCtx.Err().Error())
						return
					case <-time.After(time.Second):
					}
				}
			}
			if err != nil {
				r.setBackfillError(fmt.Sprintf("chunk [%s, %s): %v", f.Format(time.RFC3339), t.Format(time.RFC3339), err))
				r.logger.Error("backfill aborted on chunk error", "from", f, "to", t, "err", err)
				return
			}

			if len(buckets) > 0 {
				if err := r.store.UpsertTrafficBuckets5m(baseCtx, buckets); err != nil {
					r.setBackfillError(fmt.Sprintf("store chunk [%s, %s): %v", f.Format(time.RFC3339), t.Format(time.RFC3339), err))
					r.logger.Error("backfill store write failed", "from", f, "to", t, "err", err)
					return
				}
			}

			r.backfillMu.Lock()
			r.backfillState.CompletedChunks = idx + 1
			r.backfillState.RowsWritten += int64(len(buckets))
			r.backfillMu.Unlock()

			if idx < len(chunks)-1 {
				select {
				case <-baseCtx.Done():
					r.setBackfillError(baseCtx.Err().Error())
					return
				case <-time.After(sleepDur):
				}
			}
		}
		r.logger.Info("historical 5m backfill completed",
			"days", opts.Days,
			"chunks", len(chunks),
			"rows_written", r.BackfillStatus().RowsWritten,
		)
	}()

	return st, nil
}

func (r *Runner) setBackfillError(msg string) {
	r.backfillMu.Lock()
	r.backfillState.LastError = msg
	r.backfillMu.Unlock()
}
