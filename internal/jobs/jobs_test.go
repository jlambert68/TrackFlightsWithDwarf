package jobs

import (
	"context"
	"testing"
	"time"
)

func TestServerCancellationStopsJobsBeforeShutdownWait(t *testing.T) {
	serverCtx, stop := context.WithCancel(t.Context())
	defer stop()
	manager := NewManager(serverCtx)
	stopped := make(chan struct{})
	job := manager.Start("test", func(ctx context.Context, _ func(float64, string)) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})
	stop()
	waitCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	select {
	case <-stopped:
	case <-waitCtx.Done():
		t.Fatal("job kept running after server cancellation")
	}
	if err := manager.Shutdown(waitCtx); err != nil {
		t.Fatal(err)
	}
	if state := manager.Get(job.ID).State; state != Cancelled {
		t.Fatalf("job state = %s, want %s", state, Cancelled)
	}
	if job := manager.Start("test", func(context.Context, func(float64, string)) error { return nil }); job.ID != "" {
		t.Fatalf("started job %s during shutdown", job.ID)
	}
}
