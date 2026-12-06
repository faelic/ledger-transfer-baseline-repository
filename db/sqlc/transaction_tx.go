package db

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	BankingTransactionTypeDeposit          = "deposit"
	BankingTransactionTypeWithdrawal       = "withdrawal"
	BankingTransactionTypeInternalTransfer = "internal_transfer"

	BankingTransactionStatusPending = "pending"
	BankingTransactionStatusPosted  = "posted"

	IdempotencyOperationInternalTransfer = "internal_transfer"
	idempotencyResponseStatusCreated     = int16(201)

	USDPerTransferLimit = int64(1_000_000)
	USDDailyLimit       = int64(2_500_000)
	EURPerTransferLimit = int64(1_000_000)
	EURDailyLimit       = int64(2_500_000)
)

var (
	ErrInsufficientBalance        = errors.New("insufficient balance")
	ErrRecipientNotFound          = errors.New("recipient not found")
	ErrIdempotencyConflict        = errors.New("idempotency key was already used with a different request")
	ErrInvalidIdempotencyKey      = errors.New("invalid idempotency key")
	ErrPerTransferLimitExceeded   = errors.New("per-transfer limit exceeded")
	ErrDailyTransferLimitExceeded = errors.New("daily transfer limit exceeded")
)

type TransferTxParams struct {
	FromAccountPublicID pgtype.UUID `json:"from_account_id"`
	ToAccountNumber     string      `json:"-"`
	Amount              int64       `json:"amount"`
	Currency            string      `json:"currency"`
	Username            string      `json:"username"`
	Narration           string      `json:"narration"`
	CorrelationID       pgtype.UUID `json:"-"`
}

type TransferTxResult struct {
	Transaction BankingTransaction `json:"transaction"`
	Postings    []LedgerPosting    `json:"postings"`
	FromAccount Account            `json:"from_account"`
	ToAccount   Account            `json:"to_account"`
	Replayed    bool               `json:"-"`
}

type IdempotentTransferTxParams struct {
	TransferTxParams
	IdempotencyKey string
	RequestHash    []byte
}

type DepositTxParams struct {
	AccountPublicID pgtype.UUID
	Amount          int64
	Narration       string
	Actor           string
	CorrelationID   pgtype.UUID
}

type WithdrawTxParams struct {
	AccountPublicID pgtype.UUID
	Amount          int64
	Narration       string
	Actor           string
	CorrelationID   pgtype.UUID
}

type MoneyMovementTxResult struct {
	Transaction BankingTransaction
	Postings    []LedgerPosting
	Account     Account
	AuditLog    AuditLog
}

type pendingTransactionParams struct {
	TransactionType string
	Currency        string
	Amount          int64
	Narration       string
	InitiatedBy     string
}

type postingParams struct {
	LedgerAccountID int64
	Amount          int64
}

// TransferTx executes transfer statements independently. A failure can leave
// partial financial state, and concurrent unlocked reads can authorize overdrafts.
// The exported name is retained for API compatibility.
func (store *SQLStore) TransferTx(
	ctx context.Context,
	arg TransferTxParams,
) (TransferTxResult, error) {
	var result TransferTxResult
	arg.CorrelationID = auditCorrelation(arg.CorrelationID)

	err := func(q *Queries) error {
		var err error
		result, err = transferWithQueries(ctx, q, arg)
		return err
	}(store.Queries)
	if err != nil {
		return TransferTxResult{}, store.auditTransferFailure(ctx, arg, err)
	}
	return result, nil
}

// IdempotentTransferTx reserves and completes a request key using separate
// statements. A failed operation can retain an incomplete key reservation.
func (store *SQLStore) IdempotentTransferTx(
	ctx context.Context,
	arg IdempotentTransferTxParams,
) (TransferTxResult, error) {
	if arg.IdempotencyKey == "" || len(arg.IdempotencyKey) > 128 ||
		len(arg.RequestHash) != 32 {
		return TransferTxResult{}, ErrInvalidIdempotencyKey
	}

	var result TransferTxResult
	arg.CorrelationID = auditCorrelation(arg.CorrelationID)
	err := func(q *Queries) error {
		var err error
		result, err = idempotentTransferWithQueries(ctx, q, arg)
		return err
	}(store.Queries)
	if err != nil {
		return TransferTxResult{}, store.auditTransferFailure(
			ctx,
			arg.TransferTxParams,
			err,
		)
	}
	return result, nil
}

func transferWithQueries(ctx context.Context, q *Queries, arg TransferTxParams) (TransferTxResult, error) {
	var result TransferTxResult
	fromAccount, toAccount, err := loadTransferAccounts(ctx, q, arg.FromAccountPublicID, arg.ToAccountNumber)
	if err != nil {
		return result, err
	}
	fromLedger, err := validateTransfer(ctx, q, arg, fromAccount, toAccount)
	if err != nil {
		return result, err
	}
	if fromAccount.Balance < arg.Amount {
		return result, ErrInsufficientBalance
	}
	toLedger, err := customerLedgerAccount(ctx, q, toAccount.ID)
	if err != nil {
		return result, err
	}
	transaction, postings, err := createTransferLedger(ctx, q, arg, fromLedger.ID, toLedger.ID)
	if err != nil {
		return result, err
	}
	result.FromAccount, result.ToAccount, err = updateTransferBalances(ctx, q, fromAccount.ID, toAccount.ID, arg.Amount)
	if err != nil {
		return TransferTxResult{}, err
	}
	result.Transaction, err = postTransferLedger(ctx, q, arg, transaction)
	if err != nil {
		return TransferTxResult{}, err
	}
	result.Postings = postings

	return result, nil
}

func (store *SQLStore) DepositTx(
	ctx context.Context,
	arg DepositTxParams,
) (MoneyMovementTxResult, error) {
	return store.settlementMovementTx(
		ctx,
		arg.AccountPublicID,
		arg.Amount,
		arg.Narration,
		BankingTransactionTypeDeposit,
		arg.Actor,
		arg.CorrelationID,
	)
}

func (store *SQLStore) WithdrawTx(
	ctx context.Context,
	arg WithdrawTxParams,
) (MoneyMovementTxResult, error) {
	return store.settlementMovementTx(
		ctx,
		arg.AccountPublicID,
		arg.Amount,
		arg.Narration,
		BankingTransactionTypeWithdrawal,
		arg.Actor,
		arg.CorrelationID,
	)
}

func (store *SQLStore) settlementMovementTx(
	ctx context.Context,
	accountPublicID pgtype.UUID,
	amount int64,
	narration string,
	transactionType string,
	actor string,
	correlationID pgtype.UUID,
) (MoneyMovementTxResult, error) {
	var result MoneyMovementTxResult
	if amount <= 0 {
		return result, fmt.Errorf("amount must be positive")
	}
	if actor == "" {
		actor = "operator_cli"
	}
	correlationID = auditCorrelation(correlationID)

	err := store.execTx(ctx, func(q *Queries) error {
		account, err := q.GetAccountByPublicID(ctx, accountPublicID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAccountNotFound
		}
		if err != nil {
			return err
		}
		account, err = q.GetAccountForUpdate(ctx, account.ID)
		if err != nil {
			return err
		}
		if account.Status == FinancialAccountStatusClosed {
			return ErrAccountClosed
		}
		if transactionType == BankingTransactionTypeWithdrawal &&
			account.Status == FinancialAccountStatusFrozen {
			return ErrAccountFrozen
		}

		customerLedger, err := customerLedgerAccount(ctx, q, account.ID)
		if err != nil {
			return err
		}
		settlementLedger, err := q.GetSettlementLedgerAccount(
			ctx,
			pgtype.Text{String: account.Currency, Valid: true},
		)
		if err != nil {
			return err
		}

		postings := []postingParams{
			{LedgerAccountID: settlementLedger.ID, Amount: -amount},
			{LedgerAccountID: customerLedger.ID, Amount: amount},
		}
		if transactionType == BankingTransactionTypeWithdrawal {
			postings[0].Amount = amount
			postings[1].Amount = -amount
		}

		transaction, createdPostings, err := createBalancedTransaction(
			ctx,
			q,
			pendingTransactionParams{
				TransactionType: transactionType,
				Currency:        account.Currency,
				Amount:          amount,
				Narration:       narration,
				InitiatedBy:     actor,
			},
			postings,
		)
		if err != nil {
			return err
		}
		if _, err := createFinancialAudit(ctx, q, financialAuditParams{
			EntityType:    "banking_transaction",
			EntityID:      transaction.ID,
			CorrelationID: correlationID,
			EventType:     "operator_transaction_created",
			Actor:         actor,
			ToState:       BankingTransactionStatusPending,
			Metadata:      transactionAuditMetadata(transaction),
		}); err != nil {
			return err
		}

		if transactionType == BankingTransactionTypeWithdrawal {
			result.Account, err = subtractAccountBalance(ctx, q, account.ID, amount)
		} else {
			result.Account, err = q.AddAccountBalanceInternal(ctx, AddAccountBalanceInternalParams{
				ID: account.ID, Amount: amount,
			})
		}
		if err != nil {
			return err
		}

		result.Transaction, err = q.MarkBankingTransactionPosted(ctx, transaction.ID)
		result.Postings = createdPostings
		if err != nil {
			return err
		}
		result.AuditLog, err = createFinancialAudit(ctx, q, financialAuditParams{
			EntityType:    "banking_transaction",
			EntityID:      result.Transaction.ID,
			CorrelationID: correlationID,
			EventType:     "operator_transaction_posted",
			Actor:         actor,
			FromState:     BankingTransactionStatusPending,
			ToState:       BankingTransactionStatusPosted,
			Metadata:      transactionAuditMetadata(result.Transaction),
		})
		if err != nil {
			return err
		}

		return err
	})
	if err != nil {
		return MoneyMovementTxResult{}, err
	}
	return result, nil
}

func createBalancedTransaction(
	ctx context.Context,
	q *Queries,
	arg pendingTransactionParams,
	postings []postingParams,
) (BankingTransaction, []LedgerPosting, error) {
	if arg.Amount <= 0 {
		return BankingTransaction{}, nil, fmt.Errorf("amount must be positive")
	}
	if len(postings) < 2 {
		return BankingTransaction{}, nil, fmt.Errorf("at least two postings are required")
	}

	var total int64
	for _, posting := range postings {
		if posting.Amount == 0 {
			return BankingTransaction{}, nil, fmt.Errorf("posting amount cannot be zero")
		}
		total += posting.Amount
	}
	if total != 0 {
		return BankingTransaction{}, nil, fmt.Errorf("postings must balance to zero")
	}

	id, reference := newTransactionIdentity()
	transaction, err := q.CreateBankingTransaction(ctx, CreateBankingTransactionParams{
		ID:              id,
		Reference:       reference,
		TransactionType: arg.TransactionType,
		Currency:        arg.Currency,
		Amount:          arg.Amount,
		Narration:       strings.TrimSpace(arg.Narration),
		InitiatedBy:     arg.InitiatedBy,
	})
	if err != nil {
		return BankingTransaction{}, nil, err
	}

	created := make([]LedgerPosting, 0, len(postings))
	for _, posting := range postings {
		value, err := q.CreateLedgerPosting(ctx, CreateLedgerPostingParams{
			TransactionID:   transaction.ID,
			LedgerAccountID: posting.LedgerAccountID,
			Amount:          posting.Amount,
		})
		if err != nil {
			return BankingTransaction{}, nil, err
		}
		created = append(created, value)
	}
	return transaction, created, nil
}

func customerLedgerAccount(
	ctx context.Context,
	q *Queries,
	accountID int64,
) (LedgerAccount, error) {
	return q.GetCustomerLedgerAccount(
		ctx,
		pgtype.Int8{Int64: accountID, Valid: true},
	)
}

func subtractAccountBalance(
	ctx context.Context,
	q *Queries,
	accountID int64,
	amount int64,
) (Account, error) {
	account, err := q.AddAccountBalanceInternal(ctx, AddAccountBalanceInternalParams{
		ID: accountID, Amount: -amount,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrInsufficientBalance
	}
	return account, err
}

func newTransactionIdentity() (pgtype.UUID, string) {
	id := uuid.New()
	return pgtype.UUID{Bytes: id, Valid: true},
		"TXN-" + strings.ToUpper(strings.ReplaceAll(id.String(), "-", ""))
}
