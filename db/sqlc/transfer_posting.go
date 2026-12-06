package db

import (
	"context"
)

func createTransferLedger(ctx context.Context, q *Queries, arg TransferTxParams, fromLedgerID, toLedgerID int64) (BankingTransaction, []LedgerPosting, error) {
	transaction, postings, err := createBalancedTransaction(ctx, q,
		pendingTransactionParams{
			TransactionType: BankingTransactionTypeInternalTransfer,
			Currency:        arg.Currency,
			Amount:          arg.Amount,
			Narration:       arg.Narration,
			InitiatedBy:     arg.Username,
		},
		[]postingParams{{LedgerAccountID: fromLedgerID, Amount: -arg.Amount}, {LedgerAccountID: toLedgerID, Amount: arg.Amount}},
	)
	if err != nil {
		return BankingTransaction{}, nil, err
	}
	_, err = createFinancialAudit(ctx, q, financialAuditParams{
		EntityType: "banking_transaction", EntityID: transaction.ID, CorrelationID: arg.CorrelationID,
		EventType: "transfer_created", Actor: arg.Username, ToState: BankingTransactionStatusPending,
		Metadata: transactionAuditMetadata(transaction),
	})
	return transaction, postings, err
}

func updateTransferBalances(ctx context.Context, q *Queries, fromID, toID, amount int64) (Account, Account, error) {
	from, err := q.AddAccountBalanceUnconditional(ctx, AddAccountBalanceUnconditionalParams{ID: fromID, Amount: -amount})
	if err != nil {
		return Account{}, Account{}, err
	}
	to, err := q.AddAccountBalanceUnconditional(ctx, AddAccountBalanceUnconditionalParams{ID: toID, Amount: amount})
	return from, to, err
}

func postTransferLedger(ctx context.Context, q *Queries, arg TransferTxParams, transaction BankingTransaction) (BankingTransaction, error) {
	posted, err := q.MarkBankingTransactionPosted(ctx, transaction.ID)
	if err != nil {
		return BankingTransaction{}, err
	}
	_, err = createFinancialAudit(ctx, q, financialAuditParams{
		EntityType: "banking_transaction", EntityID: posted.ID, CorrelationID: arg.CorrelationID,
		EventType: "transfer_posted", Actor: arg.Username,
		FromState: BankingTransactionStatusPending, ToState: BankingTransactionStatusPosted,
		Metadata: transactionAuditMetadata(posted),
	})
	return posted, err
}
