package market

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type finalizerFunc func(context.Context) error

func (f finalizerFunc) FinalizeEligiblePayouts(ctx context.Context) error {
	return f(ctx)
}

func TestSettlementWorkerRetriesAfterErrorWithoutAPIRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	second := make(chan struct{})
	worker := NewSettlementWorker(finalizerFunc(func(passCtx context.Context) error {
		if _, ok := passCtx.Deadline(); !ok {
			t.Error("settlement pass should have a deadline")
		}
		switch calls.Add(1) {
		case 1:
			return errors.New("temporary failure")
		case 2:
			close(second)
		}
		return nil
	}), slog.New(slog.NewTextHandler(io.Discard, nil)), time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.Run(ctx)
	}()

	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("settlement worker did not retry")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("settlement worker did not stop")
	}
	require.GreaterOrEqual(t, calls.Load(), int32(2))
}

func TestSettlementWorkerCancelsRunningPass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	worker := NewSettlementWorker(finalizerFunc(func(passCtx context.Context) error {
		close(started)
		<-passCtx.Done()
		return passCtx.Err()
	}), slog.New(slog.NewTextHandler(io.Discard, nil)), time.Hour)

	go func() {
		defer close(stopped)
		worker.Run(ctx)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("settlement worker did not start")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("settlement worker did not cancel active pass")
	}
}
