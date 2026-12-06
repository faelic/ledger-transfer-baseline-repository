package db

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConcurrentTransfersPreventOverdraft(t *testing.T) {
	for _, idempotent := range []bool{false, true} {
		t.Run(fmt.Sprintf("Idempotent=%t", idempotent), func(t *testing.T) {
			result := runCompetingTransfers(t, idempotent)
			require.Equal(t, 1, result.successes)
			require.Equal(t, 1, result.insufficient)
			require.Equal(t, int64(2_000), result.sender.Balance)
			require.Equal(t, int64(8_000), result.firstRecipient.Balance+result.secondRecipient.Balance)
			requireAccountsReconciled(t, transferContext(t), result.sender.ID, result.firstRecipient.ID, result.secondRecipient.ID)
		})
	}
}
