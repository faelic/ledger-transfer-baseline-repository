package db

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func runTransferWorkload(t *testing.T, scenario string, attempts, concurrency int, funding int64) {
	t.Helper()
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", funding)
	if scenario == "reciprocal" {
		to = fundAccount(t, to, funding)
	}
	type outcome struct {
		err     error
		elapsed time.Duration
	}
	jobs := make(chan int, attempts)
	outcomes := make(chan outcome, attempts)
	var group sync.WaitGroup
	for range concurrency {
		group.Add(1)
		go func() {
			defer group.Done()
			for job := range jobs {
				source, destination := from, to
				if scenario == "reciprocal" && job%2 == 1 {
					source, destination = to, from
				}
				started := time.Now()
				_, err := executeTransfer(ctx, testStore, source, destination, 100, fmt.Sprintf("workload-%d", job))
				outcomes <- outcome{err: err, elapsed: time.Since(started)}
			}
		}()
	}
	started := time.Now()
	for i := range attempts {
		jobs <- i
	}
	close(jobs)
	group.Wait()
	close(outcomes)
	wall := time.Since(started)
	succeeded, rejected, unexpected := 0, 0, 0
	durations := make([]time.Duration, 0, attempts)
	for result := range outcomes {
		durations = append(durations, result.elapsed)
		switch {
		case result.err == nil:
			succeeded++
		case errors.Is(result.err, ErrInsufficientBalance):
			rejected++
		default:
			unexpected++
			t.Errorf("unexpected workload error: %v", result.err)
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	var sum time.Duration
	for _, duration := range durations {
		sum += duration
	}
	var used int
	require.NoError(t, testDB.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()`).Scan(&used))
	t.Logf("WORKLOAD scenario=%s attempts=%d workers=%d pool_max=%d sessions=%d successes=%d insufficient=%d unexpected=%d wall_ms=%.3f mean_ms=%.3f p95_ms=%.3f max_ms=%.3f", scenario, attempts, concurrency, testDB.Config().MaxConns, used, succeeded, rejected, unexpected, float64(wall)/float64(time.Millisecond), float64(sum)/float64(attempts)/float64(time.Millisecond), float64(durations[(len(durations)*95+99)/100-1])/float64(time.Millisecond), float64(durations[len(durations)-1])/float64(time.Millisecond))
	require.Zero(t, unexpected)
	if scenario == "insufficient" {
		require.Equal(t, 50, succeeded)
		require.Equal(t, 50, rejected)
	} else {
		require.Equal(t, attempts, succeeded)
		require.Zero(t, rejected)
	}
	first, err := testQueries.GetAccount(ctx, from.ID)
	require.NoError(t, err)
	second, err := testQueries.GetAccount(ctx, to.ID)
	require.NoError(t, err)
	expected := funding
	if scenario == "reciprocal" {
		expected = 2 * funding
		require.Equal(t, funding, first.Balance)
		require.Equal(t, funding, second.Balance)
	}
	require.Equal(t, expected, first.Balance+second.Balance)
	requireAccountsReconciled(t, ctx, from.ID, to.ID)
}
