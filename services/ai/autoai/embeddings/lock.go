package embeddings

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const lockAcquireTimeout = 10 * time.Second

var errJobBusy = errors.New("embedding job busy")

// JobLocker serializes configuration attempts across replicas.
//
//go:generate mockgen -package mock -destination mock/job_locker.go . JobLocker
type JobLocker interface {
	TryLock(ctx context.Context, id string) (func(), error)
}

type sqlJobLocker struct{ db *sql.DB }

// jobLockKey shares PostgreSQL's bigint key space with session locks. Separation
// relies on the ai.auto_embeddings: prefix; session keys hash unprefixed UUIDs.
func jobLockKey(id string) int64 {
	sum := sha256.Sum256([]byte("ai.auto_embeddings:" + id))
	return int64(binary.BigEndian.Uint64(sum[:8])) //nolint:gosec // Preserve the hash bit pattern.
}

func (l sqlJobLocker) TryLock(ctx context.Context, id string) (func(), error) {
	detached := context.WithoutCancel(ctx)

	acquire, cancel := context.WithTimeout(ctx, lockAcquireTimeout)
	defer cancel()

	conn, err := l.db.Conn(acquire)
	if err != nil {
		return nil, fmt.Errorf("connect for worker lock: %w", err)
	}

	closeConn := func() {
		if err := conn.Close(); err != nil {
			slog.Error("could not close embedding lock connection")
		}
	}

	tx, err := conn.BeginTx(detached, nil)
	if err != nil {
		closeConn()
		return nil, fmt.Errorf("begin worker lock: %w", err)
	}

	release := func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			slog.Error("could not roll back embedding lock transaction")
		}

		closeConn()
	}
	if _, err := tx.ExecContext(
		acquire,
		"SET LOCAL idle_in_transaction_session_timeout = 0",
	); err != nil {
		release()
		return nil, fmt.Errorf("configure worker lock: %w", err)
	}

	var acquired bool
	if err := tx.QueryRowContext(acquire, "SELECT pg_try_advisory_xact_lock($1)", jobLockKey(id)).
		Scan(&acquired); err != nil {
		release()
		return nil, fmt.Errorf("acquire worker lock: %w", err)
	}

	if !acquired {
		release()
		return nil, errJobBusy
	}

	return release, nil
}

// WithDatabase configures the PostgreSQL transaction-backed worker lock.
func WithDatabase(db *sql.DB) Option { return func(p *Process) { p.locker = sqlJobLocker{db: db} } }

// WithDeployment configures shared validation and recovery of deployed functions.
func WithDeployment(deployment Deployment) Option {
	return func(p *Process) { p.deployment = deployment }
}
