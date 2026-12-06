package db

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"testing"
)

func createTransferTestAccount(t *testing.T) Account {
	user := createTestOwner(t)

	account, err := testStore.CreateAccountTx(context.Background(), CreateAccountTxParams{
		Owner:    user.Username,
		Currency: "USD",
	})
	require.NoError(t, err)
	return fundAccount(t, account, 10_000)
}

func TestTransferTx(t *testing.T) {
	account1 := createTransferTestAccount(t)
	account2 := createTransferTestAccount(t)

	n := 5
	amount := int64(10)

	errs := make(chan error)
	results := make(chan TransferTxResult)

	for i := 0; i < n; i++ {
		go func() {
			ctx := context.Background()
			result, err := testStore.TransferTx(ctx, TransferTxParams{
				FromAccountPublicID: account1.PublicID,
				ToAccountNumber:     account2.AccountNumber,
				Amount:              amount,
				Currency:            account1.Currency,
				Username:            account1.Owner,
			})

			errs <- err
			results <- result
		}()
	}

	// check results
	existed := make(map[int]bool)

	for i := 0; i < n; i++ {
		err := <-errs
		require.NoError(t, err)

		result := <-results
		require.NotEmpty(t, result)

		transaction := result.Transaction
		require.Equal(t, BankingTransactionTypeInternalTransfer, transaction.TransactionType)
		require.Equal(t, BankingTransactionStatusPosted, transaction.Status)
		require.Equal(t, amount, transaction.Amount)
		require.True(t, transaction.ID.Valid)
		require.NotEmpty(t, transaction.Reference)
		require.True(t, transaction.PostedAt.Valid)

		stored, err := testQueries.GetBankingTransaction(context.Background(), transaction.ID)
		require.NoError(t, err)
		require.Equal(t, transaction.ID, stored.ID)

		require.Len(t, result.Postings, 2)
		require.Equal(t, -amount, result.Postings[0].Amount)
		require.Equal(t, amount, result.Postings[1].Amount)
		total, err := testQueries.GetLedgerPostingTotal(context.Background(), transaction.ID)
		require.NoError(t, err)
		require.Zero(t, total)

		// check accounts
		fromAccount := result.FromAccount
		require.NotEmpty(t, fromAccount)
		require.Equal(t, account1.ID, fromAccount.ID)

		toAccount := result.ToAccount
		require.NotEmpty(t, toAccount)
		require.Equal(t, account2.ID, toAccount.ID)

		//check accounts balance
		diff1 := account1.Balance - fromAccount.Balance
		diff2 := toAccount.Balance - account2.Balance
		require.Equal(t, diff1, diff2)
		require.True(t, diff1 > 0)
		require.True(t, diff1%amount == 0)

		k := int(diff1 / amount)
		require.True(t, k >= 1 && k <= n)
		require.NotContains(t, existed, k)
		existed[k] = true
	}

	// check the final updated balances
	updatedAccount1, err := testQueries.GetAccount(context.Background(), account1.ID)
	require.NotEmpty(t, updatedAccount1)
	require.NoError(t, err)

	updatedAccount2, err := testQueries.GetAccount(context.Background(), account2.ID)
	require.NotEmpty(t, updatedAccount2)
	require.NoError(t, err)

	require.Equal(t, account1.Balance-int64(n)*amount, updatedAccount1.Balance)
	require.Equal(t, account2.Balance+int64(n)*amount, updatedAccount2.Balance)
}

func TestTransferTxAccountLifecycle(t *testing.T) {
	testCases := []struct {
		name          string
		fromStatus    string
		toStatus      string
		expectedError error
	}{
		{
			name:          "FrozenSource",
			fromStatus:    FinancialAccountStatusFrozen,
			toStatus:      FinancialAccountStatusActive,
			expectedError: ErrAccountFrozen,
		},
		{
			name:       "FrozenDestinationMayReceive",
			fromStatus: FinancialAccountStatusActive,
			toStatus:   FinancialAccountStatusFrozen,
		},
		{
			name:          "ClosedSource",
			fromStatus:    FinancialAccountStatusClosed,
			toStatus:      FinancialAccountStatusActive,
			expectedError: ErrAccountClosed,
		},
		{
			name:          "ClosedDestination",
			fromStatus:    FinancialAccountStatusActive,
			toStatus:      FinancialAccountStatusClosed,
			expectedError: ErrAccountClosed,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fromAccount := createTransferTestAccount(t)
			toAccount := createTransferTestAccount(t)
			var err error
			fromAccount = setTransferTestAccountStatus(t, fromAccount, tc.fromStatus)
			toAccount = setTransferTestAccountStatus(t, toAccount, tc.toStatus)

			result, err := testStore.TransferTx(context.Background(), TransferTxParams{
				FromAccountPublicID: fromAccount.PublicID,
				ToAccountNumber:     toAccount.AccountNumber,
				Amount:              10,
				Currency:            fromAccount.Currency,
				Username:            fromAccount.Owner,
			})
			if tc.expectedError != nil {
				require.ErrorIs(t, err, tc.expectedError)
				require.Empty(t, result)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(10), result.Transaction.Amount)
			require.Len(t, result.Postings, 2)
		})
	}
}

func setTransferTestAccountStatus(t *testing.T, account Account, status string) Account {
	t.Helper()
	if status == FinancialAccountStatusClosed {
		_, err := testStore.WithdrawTx(context.Background(), WithdrawTxParams{
			AccountPublicID: account.PublicID,
			Amount:          account.Balance,
			Narration:       "Prepare account closure in test",
		})
		require.NoError(t, err)
		closed, err := testStore.CloseAccountTx(context.Background(), CloseAccountTxParams{
			PublicID: account.PublicID,
			Username: account.Owner,
		})
		require.NoError(t, err)
		return closed
	}

	updated, err := testQueries.SetAccountStatus(context.Background(), SetAccountStatusParams{
		ID: account.ID, Status: status,
	})
	require.NoError(t, err)
	return updated
}

func requireAuditEvent(t *testing.T, logs []AuditLog, eventType string) {
	t.Helper()
	for _, entry := range logs {
		if entry.EventType == eventType {
			return
		}
	}
	require.Failf(t, "missing audit event", "expected %q in %#v", eventType, logs)
}

func TestAuditLogsAreAppendOnly(t *testing.T) {
	account := createRandomAccount(t)
	logs, err := testQueries.ListAuditLogsByEntity(context.Background(), ListAuditLogsByEntityParams{EntityType: "account", EntityID: account.PublicID})
	require.NoError(t, err)
	require.NotEmpty(t, logs)
	_, err = testDB.Exec(context.Background(), "UPDATE audit_logs SET actor='changed' WHERE id=$1", logs[0].ID)
	require.Error(t, err)
	_, err = testDB.Exec(context.Background(), "DELETE FROM audit_logs WHERE id=$1", logs[0].ID)
	require.Error(t, err)
}

func createAccountWithCurrency(t *testing.T, currency string) Account {
	t.Helper()
	user := createTestOwner(t)
	account, err := testStore.CreateAccountTx(context.Background(), CreateAccountTxParams{
		Owner:    user.Username,
		Currency: currency,
	})
	require.NoError(t, err)
	return account
}

func TestTransferSuccessAndRejectionsCreateFinancialAudit(t *testing.T) {
	from := createRandomAccount(t)
	to := createAccountWithCurrency(t, from.Currency)
	from = fundAccount(t, from, 2_000)

	success := idempotentTransferTestParams(from, to, 500, "financial-audit")
	success.CorrelationID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	result, err := testStore.IdempotentTransferTx(context.Background(), success)
	require.NoError(t, err)
	logs, err := testQueries.ListAuditLogsByEntity(
		context.Background(),
		ListAuditLogsByEntityParams{
			EntityType: "banking_transaction",
			EntityID:   result.Transaction.ID,
		},
	)
	require.NoError(t, err)
	requireAuditEvent(t, logs, "transfer_created")
	requireAuditEvent(t, logs, "transfer_posted")

	insufficient := idempotentTransferTestParams(
		from,
		to,
		from.Balance+1,
		"insufficient-audit",
	)
	insufficient.CorrelationID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err = testStore.IdempotentTransferTx(context.Background(), insufficient)
	require.ErrorIs(t, err, ErrInsufficientBalance)
	logs, err = testQueries.ListAuditLogsByEntity(
		context.Background(),
		ListAuditLogsByEntityParams{
			EntityType: "transfer_attempt",
			EntityID:   insufficient.CorrelationID,
		},
	)
	require.NoError(t, err)
	requireAuditEvent(t, logs, "transfer_rejected_insufficient_funds")
	for _, entry := range logs {
		require.NotContains(t, string(entry.Metadata), to.AccountNumber)
	}

	limit := idempotentTransferTestParams(
		from,
		to,
		USDPerTransferLimit+1,
		"limit-audit",
	)
	limit.Currency = "USD"
	if from.Currency != "USD" {
		limit.Amount = EURPerTransferLimit + 1
		limit.Currency = "EUR"
	}
	limit.CorrelationID = pgtype.UUID{Bytes: uuid.New(), Valid: true}
	_, err = testStore.IdempotentTransferTx(context.Background(), limit)
	require.ErrorIs(t, err, ErrPerTransferLimitExceeded)
	logs, err = testQueries.ListAuditLogsByEntity(
		context.Background(),
		ListAuditLogsByEntityParams{
			EntityType: "transfer_attempt",
			EntityID:   limit.CorrelationID,
		},
	)
	require.NoError(t, err)
	requireAuditEvent(t, logs, "transfer_rejected_limit")

	accountLogs, err := testQueries.ListAccountFinancialAuditLogs(
		context.Background(),
		from.PublicID,
	)
	require.NoError(t, err)
	requireAuditEvent(t, accountLogs, "transfer_posted")
	requireAuditEvent(t, accountLogs, "transfer_rejected_insufficient_funds")
	requireAuditEvent(t, accountLogs, "transfer_rejected_limit")
}

type testOwner struct{ Username string }

func createTestOwner(t *testing.T) testOwner {
	t.Helper()
	return testOwner{Username: uuid.NewString()}
}
