-- Run in a separate pgAdmin Query Tool while another connection holds a lock.
SELECT pid, application_name, state, xact_start, wait_event_type, wait_event,
       pg_blocking_pids(pid) AS blocking_pids, query
FROM pg_stat_activity
WHERE datname = current_database()
  AND pid <> pg_backend_pid()
ORDER BY pid;

-- Row-update conflicts commonly appear as transactionid or tuple waits.
SELECT activity.pid, activity.application_name, locks.locktype,
       locks.mode, locks.granted, locks.relation::regclass AS relation,
       locks.transactionid, locks.page, locks.tuple
FROM pg_locks AS locks
JOIN pg_stat_activity AS activity ON activity.pid = locks.pid
WHERE activity.datname = current_database()
ORDER BY activity.pid, locks.granted, locks.locktype;

SHOW default_transaction_isolation;
SHOW lock_timeout;

-- Financial reconciliation for customer accounts.
SELECT account.id, account.balance,
       coalesce(sum(posting.amount), 0) AS ledger_balance
FROM accounts AS account
LEFT JOIN ledger_accounts AS ledger ON ledger.customer_account_id = account.id
LEFT JOIN ledger_postings AS posting ON posting.ledger_account_id = ledger.id
GROUP BY account.id, account.balance
HAVING account.balance <> coalesce(sum(posting.amount), 0);

-- Each posted transaction must independently balance.
SELECT transaction.id, count(posting.id) AS posting_count,
       coalesce(sum(posting.amount), 0) AS total
FROM banking_transactions AS transaction
LEFT JOIN ledger_postings AS posting ON posting.transaction_id = transaction.id
WHERE transaction.status = 'posted'
GROUP BY transaction.id
HAVING count(posting.id) < 2 OR coalesce(sum(posting.amount), 0) <> 0;
