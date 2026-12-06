# Ledger service

Go and PostgreSQL account transfers with a double-entry ledger and append-only
financial audits. Amounts are integer minor units; currencies are USD and EUR.
Account owners are synthetic identifiers supplied by callers. This service does
not provide HTTP endpoints, authentication, notification delivery, or a frontend.
It must not be used to move real money.

## Transfer status

Transfers currently run SQL statements independently. Unlocked balance checks
and unconditional writes allow concurrent overdrafts and partial writes after a
failure. Both direct and request-key transfer methods retain this behavior.
Deposits used for initial funding and account creation retain their transaction
boundaries. Ledger postings and financial audits remain immutable.

## Schema

Six application tables are installed by migration 1: `accounts`, `ledger_accounts`,
`banking_transactions`, `ledger_postings`, `audit_logs`, and `idempotency_keys`.
Request keys prevent a successfully committed transfer being posted again on
retry. There are no user-registration, session, email, queue, or beneficiary tables.

This is a separate schema history for fresh dedicated databases. Do not apply
it over the broader application's existing database or reuse an old migration
version. Use the provided SQL dump or a new database ending in `_test`.

## Local setup

Prerequisites: Go 1.26.6, PostgreSQL (or Docker Compose), SQLC 1.31.1,
and golang-migrate 4.19.1. GoLand and pgAdmin use the same local database.

```sh
docker compose -f compose.local.yaml up -d --wait postgres
export DB_TEST_SOURCE='postgresql://ledger:local-ledger-only@localhost:55432/ledger_task_before_test?sslmode=disable'
export DB_SOURCE="$DB_TEST_SOURCE"
docker exec ledger-local-postgres-1 createdb -U ledger ledger_task_before_test
migrate -path db/migration -database "$DB_TEST_SOURCE" up
go run ./cmd/seed
go test -count=1 -v ./db/sqlc -run '^TestTransferSequentialSmoke$'
```

Seeding requires an empty accounts table and creates three synthetic USD
accounts with balances 10,000/0/0. Initial funds have balanced deposit postings.
The dedicated database tests fail if PostgreSQL cannot be reached.

pgAdmin: localhost, port 55432, user `ledger`, password `local-ledger-only`.
The container port is bound to loopback. Inspect waits and stored balances using
`docs/lock-inspection.sql`.

## Verification

```sh
make format-check
go build ./...
go vet ./...
make generated-check
make test-invariants
go test -race -count=1 -timeout=300s ./...
```

The full financial suite exposes the starting transfer defects. Ownership,
currency, account status, per-transfer limits (1,000,000), daily limits
(2,500,000), request keys, and financial audit records are covered by tests.
Do not remove these checks when changing transaction boundaries.

`make migration-check` runs up/down/up and deletes the selected database's data;
use a separate disposable empty database for that command.

## Source layout

- `db/sqlc/transaction_tx.go`: direct and request-key transfer flow.
- `db/sqlc/transfer_accounts.go`: lookup and financial validation.
- `db/sqlc/transfer_posting.go`: ledger writes and balance updates.
- `db/sqlc/transfer_idempotency.go`: request-key reservation and replay.
- `db/sqlc/transfer_audit.go`: financial failure audits.
- `db/query/`: SQLC query definitions; generated Go is not edited by hand.
- `db/migration/`: schema changes; `cmd/seed/`: synthetic initial funding.
