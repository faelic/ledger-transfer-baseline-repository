package db

import (
	"context"
	"errors"
	"fmt"
)

func (store *SQLStore) auditTransferFailure(
	ctx context.Context,
	arg TransferTxParams,
	transferErr error,
) error {
	eventType := "transfer_failed"
	switch {
	case errors.Is(transferErr, ErrInsufficientBalance):
		eventType = "transfer_rejected_insufficient_funds"
	case errors.Is(transferErr, ErrPerTransferLimitExceeded),
		errors.Is(transferErr, ErrDailyTransferLimitExceeded):
		eventType = "transfer_rejected_limit"
	}
	auditErr := store.execTx(ctx, func(q *Queries) error {
		if _, err := createFinancialAudit(ctx, q, financialAuditParams{
			EntityType:    "transfer_attempt",
			EntityID:      arg.CorrelationID,
			CorrelationID: arg.CorrelationID,
			EventType:     eventType,
			Actor:         arg.Username,
			ToState:       "rejected",
			Message:       transferErr.Error(),
			Metadata: map[string]any{
				"amount":          arg.Amount,
				"currency":        arg.Currency,
				"from_account_id": uuidStringOrEmpty(arg.FromAccountPublicID),
			},
		}); err != nil {
			return err
		}
		return nil
	})
	if auditErr != nil {
		return errors.Join(transferErr, fmt.Errorf("record transfer failure audit: %w", auditErr))
	}
	return transferErr
}
