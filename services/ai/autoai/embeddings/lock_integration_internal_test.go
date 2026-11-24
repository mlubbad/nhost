//go:build integration

package embeddings

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nhost/nhost/services/ai/internal/livetest"
)

//nolint:paralleltest // Shares the live stack.
func TestWorkerLockIntegration(t *testing.T) {
	db, _ := livetest.Connect(t)
	locker := sqlJobLocker{db: db}
	id := uuid.NewString()

	release, err := locker.TryLock(t.Context(), id)
	if err != nil {
		t.Fatal("could not acquire worker lock")
	}

	if again, err := locker.TryLock(t.Context(), id); !errors.Is(err, errJobBusy) {
		if again != nil {
			again()
		}

		t.Fatal("second lock on the same configuration was not refused")
	}

	other, err := locker.TryLock(t.Context(), uuid.NewString())
	if err != nil {
		t.Fatal("a different configuration was blocked")
	}

	other()

	// A replica that listed the configuration before the lock was taken skips it.
	c := newLifecycleClient()
	c.config.ID = id
	worker := New(
		time.Minute,
		c,
		nil,
		slog.New(slog.DiscardHandler),
		WithDatabase(db),
		WithDeployment(&workerDeployment{
			validation:  nil,
			lookupError: nil,
			deployed:    true,
			deployments: 0,
			deployError: nil,
		}),
	)
	worker.run(t.Context(), c.config, worker.logger)

	if c.queries != 0 {
		t.Error("worker processed a locked configuration")
	}

	release()

	release, err = locker.TryLock(t.Context(), id)
	if err != nil {
		t.Fatal("released lock is not reusable")
	}

	release()
}
