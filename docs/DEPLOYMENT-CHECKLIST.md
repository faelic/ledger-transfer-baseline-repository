# Release checks

This service contains synthetic account identifiers and has no authentication or
HTTP boundary. Do not deploy it to handle real accounts or real money.

Before distributing changes, run formatting, build, vet, generation checks, the
financial integration suite, and the full race-enabled tests against a dedicated
test database. Test migration cycling on a separate disposable database. Inspect
non-negative balances, agreement with ledger postings, balanced transactions,
and append-only audit behavior. Never replace an existing application's schema
history with this fresh-database schema.
