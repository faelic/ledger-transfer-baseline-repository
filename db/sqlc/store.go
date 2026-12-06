package db

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store interface {
	Querier
	CreateAccountTx(context.Context, CreateAccountTxParams) (Account, error)
	CloseAccountTx(context.Context, CloseAccountTxParams) (Account, error)
	DepositTx(context.Context, DepositTxParams) (MoneyMovementTxResult, error)
	WithdrawTx(context.Context, WithdrawTxParams) (MoneyMovementTxResult, error)
	TransferTx(context.Context, TransferTxParams) (TransferTxResult, error)
	IdempotentTransferTx(context.Context, IdempotentTransferTxParams) (TransferTxResult, error)
}
type SQLStore struct {
	*Queries
	db *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) Store  { return &SQLStore{Queries: New(pool), db: pool} }
func textValue(value string) pgtype.Text { return pgtype.Text{String: value, Valid: value != ""} }

// executes a function within a database transaction
func (store *SQLStore) execTx(ctx context.Context, fn func(*Queries) error) error {
	tx, err := store.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}

	q := New(tx)
	err = fn(q)
	if err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("tx error: %v, rb err: %v", err, rbErr)
		}
		return err
	}
	return tx.Commit(ctx)
}
