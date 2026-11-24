package embeddings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/gqlgo/gqlgenc/clientv2"
	"github.com/nhost/nhost/services/ai/autoai/embedder"
	"github.com/nhost/nhost/services/ai/hasura"
)

type lifecycleClient struct {
	*workerClient

	config                *hasura.AiAutoEmbeddingsConfigurationFragment
	statuses, validations int
	status                *string
	started               time.Time
	statusError           bool
	onStatus              func(context.Context)
}

func (c *lifecycleClient) GetAiAutoEmbeddingsConfiguration(
	context.Context,
	string,
	...clientv2.RequestInterceptor,
) (*hasura.GetAiAutoEmbeddingsConfiguration, error) {
	return &hasura.GetAiAutoEmbeddingsConfiguration{AiAutoEmbeddingsConfiguration: c.config}, nil
}

// persist mirrors status writes into the stored row so reloads observe them.
func (c *lifecycleClient) persist(message *string) {
	if c.config != nil {
		c.config.LastError = message
	}
}

func (c *lifecycleClient) SetAiAutoEmbeddingsConfigurationLastError(
	_ context.Context,
	_ string,
	message *string,
	_ ...clientv2.RequestInterceptor,
) (*hasura.SetAiAutoEmbeddingsConfigurationLastError, error) {
	c.validations++
	c.status = message
	c.persist(message)

	return &hasura.SetAiAutoEmbeddingsConfigurationLastError{
		UpdateAiAutoEmbeddingsConfiguration: nil,
	}, nil
}

func (c *lifecycleClient) SetAiAutoEmbeddingsConfigurationRunStatus(
	ctx context.Context,
	_ string,
	started time.Time,
	message *string,
	_ ...clientv2.RequestInterceptor,
) (*hasura.SetAiAutoEmbeddingsConfigurationRunStatus, error) {
	c.statuses++
	c.status = message
	c.persist(message)

	c.started = started
	if c.onStatus != nil {
		c.onStatus(ctx)
	}

	if c.statusError {
		return nil, errTestSecretStatusFailure
	}

	return &hasura.SetAiAutoEmbeddingsConfigurationRunStatus{
		UpdateAiAutoEmbeddingsConfiguration: nil,
	}, nil
}

// newLifecycleClient returns a client whose configuration query yields one row.
func newLifecycleClient() *lifecycleClient {
	return &lifecycleClient{
		workerClient: &workerClient{
			SynchWorkerHasuraClient: nil,
			rows:                    []map[string]any{{"id": 1}},
			queries:                 0,
			mutations:               0,
			mutationError:           false,
			queryError:              false,
		},
		config:      workerConfig(),
		statuses:    0,
		validations: 0,
		status:      nil,
		started:     time.Time{},
		statusError: false,
		onStatus:    nil,
	}
}

type workerDeployment struct {
	validation  error
	lookupError error
	deployed    bool
	deployments int
	deployError error
}

func (d *workerDeployment) ValidateConfiguration(
	context.Context,
	*hasura.AiAutoEmbeddingsConfigurationFragment,
) error {
	return d.validation
}

func (d *workerDeployment) HasDeployedFunctions(
	context.Context,
	*hasura.AiAutoEmbeddingsConfigurationFragment,
) (bool, error) {
	return d.deployed, d.lookupError
}

func (d *workerDeployment) SynchAutoEmbeddingsConfiguration(
	context.Context,
	*hasura.AiAutoEmbeddingsConfigurationFragment,
	bool,
	*slog.Logger,
) error {
	d.deployments++
	return d.deployError
}

type statusWritingDeployment struct {
	*workerDeployment

	client SynchWorkerHasuraClient
}

func (d *statusWritingDeployment) SynchAutoEmbeddingsConfiguration(
	ctx context.Context,
	config *hasura.AiAutoEmbeddingsConfigurationFragment,
	remove bool,
	logger *slog.Logger,
) error {
	if err := d.workerDeployment.SynchAutoEmbeddingsConfiguration(
		ctx,
		config,
		remove,
		logger,
	); err != nil {
		message := err.Error()
		if _, statusErr := d.client.SetAiAutoEmbeddingsConfigurationLastError(
			ctx,
			config.ID,
			&message,
		); statusErr != nil {
			return fmt.Errorf("write deployment failure: %w", statusErr)
		}

		return fmt.Errorf("deploy configuration: %w", err)
	}

	// A successful deploy clears last_error, as the real deploy path does.
	if c, ok := d.client.(*lifecycleClient); ok {
		c.persist(nil)
	}

	return nil
}

type workerLocker struct {
	busy     bool
	held     bool
	releases int
}

func (l *workerLocker) TryLock(context.Context, string) (func(), error) {
	if l.busy {
		return nil, errJobBusy
	}

	l.held = true

	return func() { l.held = false; l.releases++ }, nil
}

type lifecycleCase struct {
	name                                                        string
	change                                                      func(*lifecycleClient, *workerDeployment, *workerLocker, time.Time)
	wantQueries, wantStatuses, wantValidations, wantDeployments int
}

func TestJobLifecycle(t *testing.T) {
	t.Parallel()

	tests := []lifecycleCase{
		{"success", nil, 1, 1, 0, 0},
		{
			"busy",
			func(_ *lifecycleClient, _ *workerDeployment, l *workerLocker, _ time.Time) { l.busy = true },
			0,
			0,
			0,
			0,
		},
		{
			"deleted",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, _ time.Time) { c.config = nil },
			0,
			0,
			0,
			0,
		},
		{
			"null query",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, _ time.Time) { c.config.Query = nil },
			0,
			0,
			0,
			0,
		},
		{"recent", func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, now time.Time) {
			c.config.LastRun = new(now)
		}, 0, 0, 0, 0},
		{"validation", func(_ *lifecycleClient, d *workerDeployment, _ *workerLocker, _ time.Time) {
			d.validation = errTestDeployInvalidTarget
		}, 0, 0, 1, 0},
		{
			"unchanged validation",
			func(c *lifecycleClient, d *workerDeployment, _ *workerLocker, _ time.Time) {
				c.config.LastError = new("deploy: invalid target")
				d.validation = errTestDeployInvalidTarget
			},
			0,
			0,
			0,
			0,
		},
		{
			"deploy error recovers",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, _ time.Time) {
				c.config.LastError = new("deploy: invalid target")
			},
			1,
			1,
			0,
			1,
		},
		{
			"missing tagged functions",
			func(_ *lifecycleClient, d *workerDeployment, _ *workerLocker, _ time.Time) { d.deployed = false },
			1,
			1,
			0,
			1,
		},
		{
			"failed recovery",
			func(_ *lifecycleClient, d *workerDeployment, _ *workerLocker, _ time.Time) {
				d.deployed = false
				d.deployError = errTestDeployRecoveryFailed
			},
			0,
			1,
			1,
			1,
		},
		{
			"failed deploy backs off",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, now time.Time) {
				c.config.LastError = new("deploy: track failed")
				c.config.LastRun = new(now.Add(-2 * time.Minute))
			},
			0,
			0,
			0,
			0,
		},
		{
			"failed deploy retried after backoff",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, now time.Time) {
				c.config.LastError = new("deploy: track failed")
				c.config.LastRun = new(now.Add(-6 * time.Minute))
			},
			1,
			1,
			0,
			1,
		},
		{
			"target inspection failure retries next tick",
			func(_ *lifecycleClient, d *workerDeployment, _ *workerLocker, _ time.Time) {
				d.validation = testInspectionError{}
			},
			0,
			0,
			0,
			0,
		},
		{
			"status failure",
			func(c *lifecycleClient, _ *workerDeployment, _ *workerLocker, _ time.Time) { c.statusError = true },
			1,
			1,
			0,
			0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runLifecycleCase(t, tt, nil)
		})
	}
}

// runLifecycleCase runs one job; duringJob, when set, runs while rows are embedded.
func runLifecycleCase(
	t *testing.T,
	tt lifecycleCase,
	duringJob func(*lifecycleClient),
) *lifecycleClient {
	t.Helper()

	now := time.Now()
	c := newLifecycleClient()
	d := &workerDeployment{
		validation:  nil,
		lookupError: nil,
		deployed:    true,
		deployments: 0,
		deployError: nil,
	}

	l := &workerLocker{busy: false, held: false, releases: 0}
	if tt.change != nil {
		tt.change(c, d, l, now)
	}

	var logs bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&logs, nil))
	p := New(
		time.Minute,
		c,
		embedder.Registry{
			"provider": &batchProvider{
				Embedder: nil,
				limits:   embedder.Limits{MaxInputs: 2, MaxBytes: 0},
				calls:    0,
				call: func(_ context.Context, r embedder.Request) ([][]float32, error) {
					if duringJob != nil {
						duringJob(c)
					}

					return validVectors(r), nil
				},
			},
		},
		logger,
		WithClock(func() time.Time { return now }),
		WithDeployment(&statusWritingDeployment{workerDeployment: d, client: c}),
	)
	p.locker = l
	c.onStatus = func(ctx context.Context) {
		if !l.held || ctx.Err() != nil {
			t.Error("status not detached or lock already released")
		}
	}

	p.run(t.Context(), workerConfig(), logger)

	if c.queries != tt.wantQueries || c.statuses != tt.wantStatuses ||
		c.validations != tt.wantValidations ||
		d.deployments != tt.wantDeployments ||
		l.held {
		t.Fatalf(
			"queries/status/validation/deploy/held = %d/%d/%d/%d/%v",
			c.queries,
			c.statuses,
			c.validations,
			d.deployments,
			l.held,
		)
	}

	if d.deployError != nil && (c.status == nil || *c.status != d.deployError.Error()) {
		t.Fatal("worker overwrote the specific deployment failure")
	}

	if c.statuses > 0 && !c.started.Equal(now) {
		t.Error("last_run is not attempt start")
	}

	if c.statusError {
		if !strings.Contains(logs.String(), "level=ERROR") {
			t.Error("status failure not logged")
		}

		p.run(t.Context(), workerConfig(), logger)

		if l.releases != 2 || c.queries != 2 {
			t.Error("status failure prevented the next job")
		}
	}

	return c
}

func TestConcurrentDeployErrorSurvivesRunStatus(t *testing.T) {
	t.Parallel()

	const message = "deploy: target table must be tracked in Hasura"

	c := runLifecycleCase(
		t,
		lifecycleCase{
			name:            "concurrent deploy error",
			change:          nil,
			wantQueries:     1,
			wantStatuses:    1,
			wantValidations: 0,
			wantDeployments: 0,
		},
		func(c *lifecycleClient) { c.config.LastError = new(message) },
	)

	if c.status == nil || *c.status != message {
		t.Fatalf("status = %v, want the concurrent deploy error", c.status)
	}
}

func TestCanceledJobPersistsAndReleases(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	c := newLifecycleClient()
	l := &workerLocker{busy: false, held: false, releases: 0}
	e := &batchProvider{
		Embedder: nil,
		limits:   embedder.Limits{MaxInputs: 1, MaxBytes: 0},
		calls:    0,
		call:     func(context.Context, embedder.Request) ([][]float32, error) { cancel(); return nil, context.Canceled },
	}
	p := New(
		time.Minute,
		c,
		embedder.Registry{"provider": e},
		slog.New(slog.DiscardHandler),
		WithDeployment(
			&workerDeployment{validation: nil, deployed: true, deployments: 0, deployError: nil},
		),
	)
	p.locker = l
	c.onStatus = func(ctx context.Context) {
		if ctx.Err() != nil || !l.held {
			t.Error("cancellation released lock before persistence")
		}
	}
	p.run(ctx, workerConfig(), p.logger)

	if c.statuses != 1 || l.releases != 1 || c.status == nil ||
		!strings.Contains(*c.status, "canceled") {
		t.Fatal("canceled job did not persist/release")
	}
}

var (
	errTestSecretStatusFailure  = errors.New("secret status failure")
	errTestDeployInvalidTarget  = errors.New("deploy: invalid target")
	errTestDeployRecoveryFailed = errors.New("deploy: target table is not tracked")
)

type filterClient struct {
	SynchWorkerHasuraClient

	where *hasura.AiAutoEmbeddingsConfigurationBoolExp
}

func (c *filterClient) GetAiAutoEmbeddingsConfigurations(
	_ context.Context,
	where *hasura.AiAutoEmbeddingsConfigurationBoolExp,
	_ ...clientv2.RequestInterceptor,
) (*hasura.GetAiAutoEmbeddingsConfigurations, error) {
	c.where = where
	return &hasura.GetAiAutoEmbeddingsConfigurations{AiAutoEmbeddingsConfigurations: nil}, nil
}

func TestGetJobsToRunEligibilityFilter(t *testing.T) {
	t.Parallel()

	now := time.Date(2030, time.January, 2, 3, 4, 5, 0, time.UTC)
	c := &filterClient{SynchWorkerHasuraClient: nil, where: nil}

	p := New(90*time.Second, c, nil, slog.New(slog.DiscardHandler),
		WithClock(func() time.Time { return now }))
	if _, err := p.getJobsToRun(t.Context(), p.now()); err != nil {
		t.Fatal(err)
	}

	// Check the serialized GraphQL variables, including the strict cutoff.
	encoded, err := json.Marshal(c.where)
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"mutation": map[string]any{"_is_null": false},
		"query":    map[string]any{"_is_null": false},
		"_or": []any{
			map[string]any{"lastRun": map[string]any{"_lt": "2030-01-02T03:03:20Z"}},
			map[string]any{"lastRun": map[string]any{"_is_null": true}},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("eligibility filter (-want +got):\n%s", diff)
	}
}

// testInspectionError mimics autoai's catalog read failure marker.
type testInspectionError struct{}

func (testInspectionError) Error() string      { return "deploy: could not inspect primary key" }
func (testInspectionError) InspectionFailure() {}
