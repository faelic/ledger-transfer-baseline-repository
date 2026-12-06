DROP TABLE idempotency_keys, audit_logs, ledger_postings, banking_transactions, ledger_accounts, accounts CASCADE;
DROP FUNCTION validate_banking_transaction_balance();
DROP FUNCTION protect_banking_transaction();
DROP FUNCTION enforce_pending_transaction_posting();
DROP FUNCTION prevent_ledger_posting_mutation();
DROP FUNCTION prevent_audit_mutation();
