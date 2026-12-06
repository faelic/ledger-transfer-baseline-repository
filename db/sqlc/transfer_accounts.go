package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func loadTransferAccounts(
	ctx context.Context,
	q *Queries,
	fromPublicID pgtype.UUID,
	toAccountNumber string,
) (Account, Account, error) {
	fromAccount, err := q.GetAccountByPublicID(ctx, fromPublicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, Account{}, ErrAccountNotFound
	}
	if err != nil {
		return Account{}, Account{}, err
	}
	toAccount, err := q.GetAccountByAccountNumber(ctx, toAccountNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, Account{}, ErrRecipientNotFound
	}
	if err != nil {
		return Account{}, Account{}, err
	}
	if fromAccount.ID == toAccount.ID {
		return Account{}, Account{}, ErrSameAccount
	}
	return fromAccount, toAccount, nil
}

func validateTransfer(ctx context.Context, q *Queries, arg TransferTxParams, fromAccount, toAccount Account) (LedgerAccount, error) {
	if fromAccount.Owner != arg.Username {
		return LedgerAccount{}, ErrAccountNotOwned
	}
	if fromAccount.Currency != arg.Currency || toAccount.Currency != arg.Currency {
		return LedgerAccount{}, ErrCurrencyMismatch
	}
	if fromAccount.Status == FinancialAccountStatusFrozen {
		return LedgerAccount{}, ErrAccountFrozen
	}
	if fromAccount.Status == FinancialAccountStatusClosed || toAccount.Status == FinancialAccountStatusClosed {
		return LedgerAccount{}, ErrAccountClosed
	}
	perTransferLimit, dailyLimit, err := transferLimits(arg.Currency)
	if err != nil {
		return LedgerAccount{}, err
	}
	if arg.Amount > perTransferLimit {
		return LedgerAccount{}, ErrPerTransferLimitExceeded
	}
	fromLedger, err := customerLedgerAccount(ctx, q, fromAccount.ID)
	if err != nil {
		return LedgerAccount{}, err
	}
	dailyTotal, err := q.GetDailyOutgoingTransferTotal(ctx, fromLedger.ID)
	if err != nil {
		return LedgerAccount{}, err
	}
	if dailyTotal > dailyLimit-arg.Amount {
		return LedgerAccount{}, ErrDailyTransferLimitExceeded
	}
	return fromLedger, nil
}

func transferLimits(currency string) (int64, int64, error) {
	switch currency {
	case "USD":
		return USDPerTransferLimit, USDDailyLimit, nil
	case "EUR":
		return EURPerTransferLimit, EURDailyLimit, nil
	default:
		return 0, 0, ErrCurrencyMismatch
	}
}
