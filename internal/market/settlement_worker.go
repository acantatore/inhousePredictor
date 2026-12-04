package market

import (
	"context"
	"log/slog"
	"time"
)

type eligiblePayoutFinalizer interface {
	FinalizeEligiblePayouts(context.Context) error
}

// SettlementWorker periodically settles eligible markets without requiring an API request.
type SettlementWorker struct {
	finalizer eligiblePayoutFinalizer
	logger    *slog.Logger
	interval  time.Duration
}

func NewSettlementWorker(finalizer eligiblePayoutFinalizer, logger *slog.Logger, interval time.Duration) *SettlementWorker {
	if logger == nil {
		logger = slog.Default()
	}
	if interval <= 0 {
		interval = time.Minute
	}
	return &SettlementWorker{finalizer: finalizer, logger: logger, interval: interval}
}

// Run performs an initial pass and then polls until the service context is cancelled.
// It never overlaps two passes in the same worker.
func (w *SettlementWorker) Run(ctx context.Context) {
	if w.finalizer == nil {
		w.logger.Error("settlement worker has no payout finalizer")
		return
	}
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		passCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := w.finalizer.FinalizeEligiblePayouts(passCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			w.logger.Error("settlement pass failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
