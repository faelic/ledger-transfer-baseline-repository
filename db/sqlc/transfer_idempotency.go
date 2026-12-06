package db

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func idempotentTransferWithQueries(ctx context.Context, q *Queries, arg IdempotentTransferTxParams) (TransferTxResult, error) {
	var result TransferTxResult
	keyParams := DeleteExpiredIdempotencyKeyParams{
		Username:       arg.Username,
		Operation:      IdempotencyOperationInternalTransfer,
		IdempotencyKey: arg.IdempotencyKey,
	}
	if err := q.DeleteExpiredIdempotencyKey(ctx, keyParams); err != nil {
		return result, err
	}

	_, err := q.CreateIdempotencyKey(ctx, CreateIdempotencyKeyParams{
		Username:       arg.Username,
		Operation:      IdempotencyOperationInternalTransfer,
		IdempotencyKey: arg.IdempotencyKey,
		RequestHash:    arg.RequestHash,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		existing, getErr := q.GetIdempotencyKeyForUpdate(
			ctx,
			GetIdempotencyKeyForUpdateParams(keyParams),
		)
		if getErr != nil {
			return result, getErr
		}
		if !bytes.Equal(existing.RequestHash, arg.RequestHash) {
			return result, ErrIdempotencyConflict
		}
		if !existing.TransactionID.Valid || len(existing.ResultSnapshot) == 0 {
			return result, fmt.Errorf("incomplete idempotency record")
		}
		if unmarshalErr := json.Unmarshal(existing.ResultSnapshot, &result); unmarshalErr != nil {
			return result, fmt.Errorf("decode idempotency result: %w", unmarshalErr)
		}
		result.Replayed = true
		return result, nil
	}
	if err != nil {
		return result, err
	}

	result, err = transferWithQueries(ctx, q, arg.TransferTxParams)
	if err != nil {
		return result, err
	}
	snapshot, err := json.Marshal(result)
	if err != nil {
		return result, fmt.Errorf("encode idempotency result: %w", err)
	}
	_, err = q.CompleteIdempotencyKey(ctx, CompleteIdempotencyKeyParams{
		Username:       arg.Username,
		Operation:      IdempotencyOperationInternalTransfer,
		IdempotencyKey: arg.IdempotencyKey,
		TransactionID:  result.Transaction.ID,
		ResponseStatus: pgtype.Int2{
			Int16: idempotencyResponseStatusCreated,
			Valid: true,
		},
		ResultSnapshot: snapshot,
	})
	return result, err
}
