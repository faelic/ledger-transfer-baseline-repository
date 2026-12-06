package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransferTxInsufficientBalance(t *testing.T) {
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", 100)
	before := snapshotFinancial(t, ctx, from.ID, to.ID)
	_, err := executeTransfer(ctx, testStore, from, to, 101, "")
	require.ErrorIs(t, err, ErrInsufficientBalance)
	require.Equal(t, before, snapshotFinancial(t, ctx, from.ID, to.ID))
	requireAccountsReconciled(t, ctx, from.ID, to.ID)
}

func TestConcurrentTransfersCannotExceedDailyLimit(t *testing.T) {
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", 5_000_000)
	start := make(chan struct{})
	results := make(chan error, 3)
	for i := range 3 {
		go func(i int) {
			<-start
			_, err := executeTransfer(ctx, testStore, from, to, 1_000_000, fmt.Sprintf("daily-%d", i))
			results <- err
		}(i)
	}
	close(start)
	succeeded, rejected := 0, 0
	for range 3 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrDailyTransferLimitExceeded):
				rejected++
			default:
				require.NoError(t, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	require.Equal(t, 2, succeeded)
	require.Equal(t, 1, rejected)
	source, err := testQueries.GetAccount(ctx, from.ID)
	require.NoError(t, err)
	require.Equal(t, int64(3_000_000), source.Balance)
	requireAccountsReconciled(t, ctx, from.ID, to.ID)
}

func TestCloseAccountTxSerializesWithIncomingTransfer(t *testing.T) {
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", 100)
	start := make(chan struct{})
	sent := make(chan error, 1)
	closed := make(chan error, 1)
	go func() { <-start; _, err := executeTransfer(ctx, testStore, from, to, 10, ""); sent <- err }()
	go func() {
		<-start
		_, err := testStore.CloseAccountTx(ctx, CloseAccountTxParams{PublicID: to.PublicID, Username: to.Owner})
		closed <- err
	}()
	close(start)
	var transferErr, closeErr error
	select {
	case transferErr = <-sent:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case closeErr = <-closed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if transferErr == nil {
		require.ErrorIs(t, closeErr, ErrAccountBalanceNotZero)
	} else {
		require.ErrorIs(t, transferErr, ErrAccountClosed)
		require.NoError(t, closeErr)
	}
	final, err := testQueries.GetAccount(ctx, to.ID)
	require.NoError(t, err)
	if final.Status == FinancialAccountStatusClosed {
		require.Zero(t, final.Balance)
	} else {
		require.Equal(t, int64(10), final.Balance)
	}
	requireAccountsReconciled(t, ctx, from.ID, to.ID)
}

func TestTransferValidationPrecedence(t *testing.T) {
	ctx := transferContext(t)
	from, to := createLimitTestAccounts(t, "USD", 1)
	_, err := executeTransfer(ctx, testStore, from, to, USDPerTransferLimit+1, "")
	require.ErrorIs(t, err, ErrPerTransferLimitExceeded)
	from, to = createLimitTestAccounts(t, "USD", USDDailyLimit)
	for _, amount := range []int64{1_000_000, 1_000_000, 500_000} {
		_, err = executeTransfer(ctx, testStore, from, to, amount, "")
		require.NoError(t, err)
	}
	_, err = executeTransfer(ctx, testStore, from, to, 1, "")
	require.ErrorIs(t, err, ErrDailyTransferLimitExceeded)
}
