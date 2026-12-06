package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransferRollbackAfterDebit(t *testing.T) {
	for _, idempotent := range []bool{false, true} {
		t.Run(fmt.Sprintf("Idempotent=%t", idempotent), func(t *testing.T) {
			ctx := transferContext(t)
			from, to := createLimitTestAccounts(t, "USD", 10_000)
			before := snapshotFinancial(t, ctx, from.ID, to.ID)
			rejectTransferCredit(t, ctx, to.ID)
			key := ""
			if idempotent {
				key = "credit-failure"
			}
			_, err := executeTransfer(ctx, testStore, from, to, 8_000, key)
			require.ErrorContains(t, err, "injected destination credit failure")
			after := snapshotFinancial(t, ctx, from.ID, to.ID)
			t.Logf("ROLLBACK before=%+v after=%+v", before, after)
			require.Equal(t, before, after)
			requireNoTransferRecords(t, ctx, from.Owner, key)
			requireAccountsReconciled(t, ctx, from.ID, to.ID)
		})
	}
}
