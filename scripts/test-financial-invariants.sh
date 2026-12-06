#!/usr/bin/env bash
set -euo pipefail
: "${DB_TEST_SOURCE:?DB_TEST_SOURCE is required}"
pattern='^(TestDatabaseRejectsUnbalancedPostedTransaction|TestLedgerRecordsAreImmutable|TestAuditLogsAreAppendOnly|TestIdempotentTransferTxConcurrentRetriesPostOnce|TestTransferSuccessAndRejectionsCreateFinancialAudit)$'
go test -race -count=1 ./db/sqlc -run "$pattern"
