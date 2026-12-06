CREATE TABLE accounts (
  id bigserial PRIMARY KEY,
  public_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  owner varchar NOT NULL,
  account_number varchar NOT NULL UNIQUE,
  balance bigint NOT NULL DEFAULT 0,
  currency varchar NOT NULL CHECK (currency IN ('USD', 'EUR')),
  status varchar NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'frozen', 'closed')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  closed_at timestamptz,
  CHECK (account_number ~ '^[0-9]{10}$'),
  CHECK ((status = 'closed' AND closed_at IS NOT NULL AND balance = 0) OR (status <> 'closed' AND closed_at IS NULL))
);
CREATE INDEX accounts_owner_idx ON accounts(owner);

CREATE TABLE ledger_accounts (
  id bigserial PRIMARY KEY,
  public_id uuid NOT NULL DEFAULT gen_random_uuid(),
  customer_account_id bigint,
  code varchar,
  kind varchar NOT NULL,
  currency varchar NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ledger_accounts_public_id_key UNIQUE (public_id),
  CONSTRAINT ledger_accounts_customer_account_id_key UNIQUE (customer_account_id),
  CONSTRAINT ledger_accounts_code_key UNIQUE (code),
  CONSTRAINT ledger_accounts_customer_account_id_fkey
    FOREIGN KEY (customer_account_id) REFERENCES accounts (id),
  CONSTRAINT ledger_accounts_kind_check
    CHECK (kind IN ('customer', 'settlement')),
  CONSTRAINT ledger_accounts_shape_check
    CHECK (
      (kind = 'customer' AND customer_account_id IS NOT NULL AND code IS NULL)
      OR (kind = 'settlement' AND customer_account_id IS NULL AND code IS NOT NULL)
    )
);

CREATE INDEX ledger_accounts_kind_currency_idx
  ON ledger_accounts (kind, currency, id);

CREATE TABLE banking_transactions (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  reference varchar NOT NULL UNIQUE,
  transaction_type varchar NOT NULL,
  status varchar NOT NULL DEFAULT 'pending',
  currency varchar NOT NULL,
  amount bigint NOT NULL,
  narration varchar NOT NULL DEFAULT '',
  initiated_by varchar NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  posted_at timestamptz,
  CONSTRAINT banking_transactions_type_check
    CHECK (transaction_type IN ('deposit', 'withdrawal', 'internal_transfer')),
  CONSTRAINT banking_transactions_status_check
    CHECK (status IN ('pending', 'posted')),
  CONSTRAINT banking_transactions_amount_positive
    CHECK (amount > 0),
  CONSTRAINT banking_transactions_status_timestamp_check
    CHECK ((status = 'pending' AND posted_at IS NULL)
        OR (status = 'posted' AND posted_at IS NOT NULL))
);

CREATE INDEX banking_transactions_created_at_idx
  ON banking_transactions (created_at DESC, id);

CREATE INDEX banking_transactions_type_status_idx
  ON banking_transactions (transaction_type, status, created_at DESC);

CREATE TABLE ledger_postings (
  id bigserial PRIMARY KEY,
  transaction_id uuid NOT NULL,
  ledger_account_id bigint NOT NULL,
  amount bigint NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ledger_postings_transaction_id_fkey
    FOREIGN KEY (transaction_id) REFERENCES banking_transactions (id),
  CONSTRAINT ledger_postings_ledger_account_id_fkey
    FOREIGN KEY (ledger_account_id) REFERENCES ledger_accounts (id),
  CONSTRAINT ledger_postings_transaction_account_key
    UNIQUE (transaction_id, ledger_account_id),
  CONSTRAINT ledger_postings_amount_nonzero
    CHECK (amount <> 0)
);

CREATE INDEX ledger_postings_account_created_idx
  ON ledger_postings (ledger_account_id, created_at, id);

INSERT INTO ledger_accounts (code, kind, currency)
SELECT 'settlement:' || currency, 'settlement', currency
FROM (VALUES ('USD'), ('EUR')) AS supported(currency);


CREATE FUNCTION prevent_ledger_posting_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  RAISE EXCEPTION 'ledger_postings is append-only; % is not allowed', TG_OP;
END;
$$;

CREATE TRIGGER ledger_postings_immutable
BEFORE UPDATE OR DELETE OR TRUNCATE ON ledger_postings
FOR EACH STATEMENT
EXECUTE FUNCTION prevent_ledger_posting_mutation();

CREATE FUNCTION enforce_pending_transaction_posting()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  transaction_status varchar;
BEGIN
  SELECT status INTO transaction_status
  FROM banking_transactions
  WHERE id = NEW.transaction_id;

  IF transaction_status IS DISTINCT FROM 'pending' THEN
    RAISE EXCEPTION 'postings may only be added to pending transactions';
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER ledger_postings_pending_transaction
BEFORE INSERT ON ledger_postings
FOR EACH ROW
EXECUTE FUNCTION enforce_pending_transaction_posting();

CREATE FUNCTION protect_banking_transaction()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF TG_OP IN ('DELETE', 'TRUNCATE') THEN
    RAISE EXCEPTION 'banking_transactions is append-only; % is not allowed', TG_OP;
  END IF;

  IF NEW.id IS DISTINCT FROM OLD.id
    OR NEW.reference IS DISTINCT FROM OLD.reference
    OR NEW.transaction_type IS DISTINCT FROM OLD.transaction_type
    OR NEW.currency IS DISTINCT FROM OLD.currency
    OR NEW.amount IS DISTINCT FROM OLD.amount
    OR NEW.narration IS DISTINCT FROM OLD.narration
    OR NEW.initiated_by IS DISTINCT FROM OLD.initiated_by
    OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
    RAISE EXCEPTION 'banking transaction financial details are immutable';
  END IF;

  IF OLD.status = 'pending' AND NEW.status = 'posted'
    AND OLD.posted_at IS NULL AND NEW.posted_at IS NOT NULL THEN
    RETURN NEW;
  END IF;

  RAISE EXCEPTION 'invalid banking transaction state transition from % to %',
    OLD.status, NEW.status;
END;
$$;

CREATE TRIGGER banking_transactions_protected_rows
BEFORE UPDATE OR DELETE ON banking_transactions
FOR EACH ROW
EXECUTE FUNCTION protect_banking_transaction();

CREATE TRIGGER banking_transactions_protected_truncate
BEFORE TRUNCATE ON banking_transactions
FOR EACH STATEMENT
EXECUTE FUNCTION protect_banking_transaction();

CREATE FUNCTION validate_banking_transaction_balance()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  target_transaction_id uuid;
  transaction_status varchar;
  transaction_currency varchar;
  transaction_amount bigint;
  posting_count bigint;
  posting_total bigint;
  posting_absolute_total bigint;
  currency_mismatch_count bigint;
BEGIN
  IF TG_TABLE_NAME = 'banking_transactions' THEN
    target_transaction_id := NEW.id;
  ELSE
    target_transaction_id := NEW.transaction_id;
  END IF;

  SELECT status, currency, amount
  INTO transaction_status, transaction_currency, transaction_amount
  FROM banking_transactions
  WHERE id = target_transaction_id;

  IF transaction_status = 'posted' THEN
    SELECT
      count(*),
      coalesce(sum(posting.amount), 0),
      coalesce(sum(abs(posting.amount)), 0),
      count(*) FILTER (WHERE ledger.currency <> transaction_currency)
    INTO
      posting_count,
      posting_total,
      posting_absolute_total,
      currency_mismatch_count
    FROM ledger_postings AS posting
    JOIN ledger_accounts AS ledger ON ledger.id = posting.ledger_account_id
    WHERE posting.transaction_id = target_transaction_id;

    IF posting_count < 2
      OR posting_total <> 0
      OR posting_absolute_total <> transaction_amount * 2
      OR currency_mismatch_count <> 0 THEN
      RAISE EXCEPTION
        'invalid ledger postings for transaction %: count %, total %, absolute total %, currency mismatches %',
        target_transaction_id,
        posting_count,
        posting_total,
        posting_absolute_total,
        currency_mismatch_count;
    END IF;

  END IF;

  RETURN NEW;
END;
$$;

CREATE CONSTRAINT TRIGGER banking_transactions_balanced
AFTER INSERT OR UPDATE ON banking_transactions
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW
EXECUTE FUNCTION validate_banking_transaction_balance();

CREATE CONSTRAINT TRIGGER ledger_postings_balanced
AFTER INSERT ON ledger_postings
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW
EXECUTE FUNCTION validate_banking_transaction_balance();

CREATE TABLE audit_logs (
  id bigserial PRIMARY KEY,
  entity_type varchar NOT NULL,
  entity_id uuid NOT NULL,
  correlation_id uuid NOT NULL,
  event_type varchar NOT NULL,
  actor varchar NOT NULL,
  from_state varchar,
  to_state varchar,
  message text,
  metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE audit_logs IS
  'Append-only audit history. Intentionally has no foreign keys so records survive entity retention cleanup.';

CREATE INDEX audit_logs_entity_idx
  ON audit_logs (entity_type, entity_id, created_at, id);

CREATE INDEX audit_logs_correlation_idx
  ON audit_logs (correlation_id, created_at, id);

CREATE INDEX audit_logs_created_at_idx
  ON audit_logs (created_at DESC, id DESC);

CREATE FUNCTION prevent_audit_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'audit_logs is append-only';
END;
$$;
CREATE TRIGGER audit_logs_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON audit_logs
FOR EACH STATEMENT EXECUTE FUNCTION prevent_audit_mutation();

CREATE TABLE idempotency_keys (
  id bigserial PRIMARY KEY,
  username varchar NOT NULL,
  operation varchar NOT NULL,
  idempotency_key varchar NOT NULL,
  request_hash bytea NOT NULL,
  transaction_id uuid,
  response_status smallint,
  result_snapshot jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL DEFAULT (now() + interval '24 hours'),
  CONSTRAINT idempotency_keys_transaction_id_fkey
    FOREIGN KEY (transaction_id) REFERENCES banking_transactions (id),
  CONSTRAINT idempotency_keys_owner_operation_key
    UNIQUE (username, operation, idempotency_key),
  CONSTRAINT idempotency_keys_operation_check
    CHECK (operation IN ('internal_transfer')),
  CONSTRAINT idempotency_keys_key_length_check
    CHECK (length(idempotency_key) BETWEEN 1 AND 128),
  CONSTRAINT idempotency_keys_request_hash_length_check
    CHECK (octet_length(request_hash) = 32),
  CONSTRAINT idempotency_keys_completion_check
    CHECK (
      (transaction_id IS NULL AND response_status IS NULL AND result_snapshot IS NULL)
      OR
      (transaction_id IS NOT NULL AND response_status IS NOT NULL AND result_snapshot IS NOT NULL)
    ),
  CONSTRAINT idempotency_keys_expiry_check
    CHECK (expires_at > created_at)
);

CREATE INDEX idempotency_keys_expires_at_idx
  ON idempotency_keys (expires_at);

COMMENT ON TABLE idempotency_keys IS
  'Short-lived deduplication records for safely retrying money-moving requests.';

COMMENT ON COLUMN idempotency_keys.request_hash IS
  'SHA-256 hash of the normalized request payload; prevents reuse with different instructions.';

COMMENT ON COLUMN idempotency_keys.result_snapshot IS
  'Original committed domain result returned for identical retries.';
