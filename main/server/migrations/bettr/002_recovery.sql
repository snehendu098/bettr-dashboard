-- +goose Up
ALTER TABLE claims ADD COLUMN external_id text, ADD COLUMN external_version bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX claims_external ON claims (org_id, external_id);

CREATE TABLE recovery_cases (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES orgs(id),
    claim_id uuid NOT NULL UNIQUE REFERENCES claims(id) ON DELETE CASCADE,
    scenario_id text,
    is_demo boolean NOT NULL,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN
        ('queued','calling','awaiting_review','follow_up_scheduled','resolved','escalated','failed','cancelled')),
    detail text NOT NULL DEFAULT '',
    follow_up_at timestamptz,
    phone_enc bytea, -- encrypted, wiped when the case closes
    phone_hash bytea NOT NULL,
    phone_last4 text NOT NULL,
    consent_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz
);

CREATE TABLE case_events (
    id bigserial PRIMARY KEY,
    case_id uuid NOT NULL REFERENCES recovery_cases(id) ON DELETE CASCADE,
    state text NOT NULL,
    detail text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX case_events_case ON case_events (case_id, id);

-- Calls made before cases existed were demo tests and cannot be continued.
DELETE FROM investigations;
ALTER TABLE investigations
    ADD COLUMN case_id uuid NOT NULL REFERENCES recovery_cases(id) ON DELETE CASCADE,
    ADD COLUMN attempt int NOT NULL,
    ADD COLUMN dial_started_at timestamptz,
    ADD COLUMN written_back_at timestamptz,
    ADD CONSTRAINT investigations_attempt UNIQUE (case_id, attempt),
    ALTER COLUMN token_hash DROP NOT NULL,
    DROP COLUMN scenario_id, DROP COLUMN phone_last4, DROP COLUMN consent_at;

CREATE TABLE review_tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    case_id uuid NOT NULL REFERENCES recovery_cases(id) ON DELETE CASCADE,
    investigation_id uuid NOT NULL UNIQUE REFERENCES investigations(id) ON DELETE CASCADE,
    action text NOT NULL,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','approved','rejected')),
    created_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz
);

CREATE TABLE webhook_receipts (
    event_id text PRIMARY KEY,
    received_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE webhook_receipts, review_tasks;
DELETE FROM investigations;
ALTER TABLE investigations
    DROP COLUMN case_id, DROP COLUMN attempt, DROP COLUMN dial_started_at, DROP COLUMN written_back_at,
    ALTER COLUMN token_hash SET NOT NULL,
    ADD COLUMN scenario_id text, ADD COLUMN phone_last4 text NOT NULL, ADD COLUMN consent_at timestamptz NOT NULL;
DROP TABLE case_events, recovery_cases;
DROP INDEX claims_external;
ALTER TABLE claims DROP COLUMN external_id, DROP COLUMN external_version;
