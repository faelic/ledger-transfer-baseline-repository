package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransferSequentialSmoke(t *testing.T) {
	from, to := createLimitTestAccounts(t, "USD", 10_000)
	result, err := testStore.TransferTx(context.Background(), TransferTxParams{
		FromAccountPublicID: from.PublicID, ToAccountNumber: to.AccountNumber,
		Amount: 8_000, Currency: "USD", Username: from.Owner,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2_000), result.FromAccount.Balance)
	require.Equal(t, int64(8_000), result.ToAccount.Balance)
	requireBalancedPostings(t, result.Transaction, result.Postings)
}
