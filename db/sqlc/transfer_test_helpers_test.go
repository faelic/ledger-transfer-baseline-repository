package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func transferContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	return ctx
}

type transferWorker struct {
	store Store
	pid   int32
}

func newTransferWorker(t *testing.T, ctx context.Context) transferWorker {
	t.Helper()
	config := testDB.Config().Copy()
	config.MaxConns = 1
	config.MinConns = 0
	config.ConnConfig.RuntimeParams["application_name"] = "transfer-" + uuid.NewString()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	var pid int32
	require.NoError(t, pool.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
	return transferWorker{store: NewStore(pool), pid: pid}
}

func executeTransfer(ctx context.Context, store Store, from, to Account, amount int64, key string) (TransferTxResult, error) {
	if key != "" {
		return store.IdempotentTransferTx(ctx, idempotentTransferTestParams(from, to, amount, key))
	}
	return store.TransferTx(ctx, TransferTxParams{FromAccountPublicID: from.PublicID, ToAccountNumber: to.AccountNumber, Amount: amount, Currency: from.Currency, Username: from.Owner})
}

func requireAccountsReconciled(t *testing.T, ctx context.Context, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		account, err := testQueries.GetAccount(ctx, id)
		require.NoError(t, err)
		ledger, err := customerLedgerAccount(ctx, testQueries, id)
		require.NoError(t, err)
		balance, err := testQueries.GetLedgerAccountBalance(ctx, ledger.ID)
		require.NoError(t, err)
		require.GreaterOrEqual(t, account.Balance, int64(0))
		require.Equal(t, account.Balance, balance)
	}
	var invalid int
	require.NoError(t, testDB.QueryRow(ctx, `SELECT count(*) FROM (
 SELECT transaction.id FROM banking_transactions AS transaction
 JOIN ledger_postings AS posting ON posting.transaction_id=transaction.id
 WHERE transaction.id IN (SELECT p.transaction_id FROM ledger_postings p JOIN ledger_accounts a ON a.id=p.ledger_account_id WHERE a.customer_account_id=ANY($1::bigint[]))
 AND transaction.status IN ('posted','reversed')
 GROUP BY transaction.id HAVING count(*) <> 2 OR sum(posting.amount) <> 0) AS invalid`, ids).Scan(&invalid))
	require.Zero(t, invalid)
}

type financialSnapshot struct {
	transactions, postings int64
	balances               []int64
}

func snapshotFinancial(t *testing.T, ctx context.Context, ids ...int64) financialSnapshot {
	t.Helper()
	var snapshot financialSnapshot
	require.NoError(t, testDB.QueryRow(ctx, `SELECT count(DISTINCT p.transaction_id),count(*) FROM ledger_postings p JOIN ledger_accounts a ON a.id=p.ledger_account_id WHERE a.customer_account_id=ANY($1::bigint[])`, ids).Scan(&snapshot.transactions, &snapshot.postings))
	for _, id := range ids {
		account, err := testQueries.GetAccount(ctx, id)
		require.NoError(t, err)
		snapshot.balances = append(snapshot.balances, account.Balance)
	}
	return snapshot
}

type transferCompetition struct {
	successes       int
	insufficient    int
	sender          Account
	firstRecipient  Account
	secondRecipient Account
}

func runCompetingTransfers(t *testing.T, idempotent bool) transferCompetition {
	t.Helper()
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", 10_000)
	other := createAccountWithCurrency(t, "USD")
	workers := []transferWorker{newTransferWorker(t, ctx), newTransferWorker(t, ctx)}
	require.NotEqual(t, workers[0].pid, workers[1].pid)
	holder, err := testDB.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = holder.Rollback(cleanup)
	})
	_, err = New(holder).GetAccountForUpdate(ctx, from.ID)
	require.NoError(t, err)
	results := make(chan error, 2)
	for i, destination := range []Account{to, other} {
		go func(i int, destination Account) {
			key := ""
			if idempotent {
				key = fmt.Sprintf("competing-%d", i)
			}
			_, err := executeTransfer(ctx, workers[i].store, from, destination, 8_000, key)
			results <- err
		}(i, destination)
	}
	pids := []int32{workers[0].pid, workers[1].pid}
	require.Eventually(t, func() bool {
		var count int
		err := testDB.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid = ANY($1::int[]) AND wait_event_type = 'Lock'`, pids).Scan(&count)
		return err == nil && count == 2
	}, 8*time.Second, 10*time.Millisecond, "both independent connections must reach a database lock wait")
	rows, err := testDB.Query(ctx, `SELECT pid, state, wait_event_type, wait_event, pg_blocking_pids(pid), query FROM pg_stat_activity WHERE pid = ANY($1::int[]) ORDER BY pid`, pids)
	require.NoError(t, err)
	for rows.Next() {
		var pid int32
		var state, kind, event, query string
		var blockers []int32
		require.NoError(t, rows.Scan(&pid, &state, &kind, &event, &blockers, &query))
		t.Logf("LOCK pid=%d state=%s wait=%s/%s blockers=%v query=%s", pid, state, kind, event, blockers, query)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	if value := os.Getenv("TRANSFER_LOCK_HOLD"); value != "" {
		hold, err := time.ParseDuration(value)
		require.NoError(t, err)
		require.True(t, hold > 0 && hold <= 20*time.Second)
		t.Logf("holding observed lock state for %s", hold)
		timer := time.NewTimer(hold)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			t.Fatal(ctx.Err())
		}
	}
	require.NoError(t, holder.Rollback(ctx))
	succeeded, rejected := 0, 0
	for range 2 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrInsufficientBalance):
				rejected++
			default:
				require.NoError(t, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	source, err := testQueries.GetAccount(ctx, from.ID)
	require.NoError(t, err)
	first, err := testQueries.GetAccount(ctx, to.ID)
	require.NoError(t, err)
	second, err := testQueries.GetAccount(ctx, other.ID)
	require.NoError(t, err)
	t.Logf("RESULT successes=%d insufficient=%d source=%d recipients=%d,%d total=%d", succeeded, rejected, source.Balance, first.Balance, second.Balance, source.Balance+first.Balance+second.Balance)
	return transferCompetition{successes: succeeded, insufficient: rejected, sender: source, firstRecipient: first, secondRecipient: second}
}

func rejectTransferCredit(t *testing.T, ctx context.Context, accountID int64) {
	t.Helper()
	name := pgx.Identifier{"reject_credit_" + fmt.Sprint(accountID)}.Sanitize()
	statement := fmt.Sprintf(`
CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.id = %d AND NEW.balance > OLD.balance THEN
    RAISE EXCEPTION 'injected destination credit failure';
  END IF;
  RETURN NEW;
END;
$$;
CREATE TRIGGER %s BEFORE UPDATE ON accounts
FOR EACH ROW EXECUTE FUNCTION %s();`, name, accountID, name, name)
	_, err := testDB.Exec(ctx, statement)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := testDB.Exec(cleanup, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON accounts; DROP FUNCTION IF EXISTS %s();", name, name))
		require.NoError(t, err)
	})
}

func requireNoTransferRecords(t *testing.T, ctx context.Context, owner, key string) {
	t.Helper()
	var count int
	if key != "" {
		require.NoError(t, testDB.QueryRow(ctx,
			"SELECT count(*) FROM idempotency_keys WHERE username=$1 AND idempotency_key=$2", owner, key).Scan(&count))
		require.Zero(t, count)
	}
	require.NoError(t, testDB.QueryRow(ctx,
		"SELECT count(*) FROM banking_transactions WHERE initiated_by=$1 AND transaction_type='internal_transfer'", owner).Scan(&count))
	require.Zero(t, count)
}
