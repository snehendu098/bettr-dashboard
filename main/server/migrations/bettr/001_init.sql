-- +goose Up
CREATE TABLE orgs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL UNIQUE,
    npi text NOT NULL,
    tin text NOT NULL,
    callback_phone text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE claims (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES orgs(id),
    is_demo boolean NOT NULL DEFAULT false,
    claim_number text NOT NULL,
    payer_name text NOT NULL,
    patient_name text NOT NULL,
    patient_dob date NOT NULL,
    member_id text NOT NULL,
    service_date date NOT NULL,
    submitted_on date NOT NULL,
    procedure_summary text NOT NULL,
    billed_cents bigint NOT NULL CHECK (billed_cents >= 0),
    paid_cents bigint NOT NULL DEFAULT 0 CHECK (paid_cents >= 0),
    financial_status text NOT NULL
        CHECK (financial_status IN ('submitted','denied','delayed','underpaid','paid','written_off')),
    known_issue text NOT NULL,
    documents jsonb NOT NULL DEFAULT '[]',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX claims_org ON claims (org_id, created_at DESC);

CREATE TABLE investigations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id uuid NOT NULL REFERENCES orgs(id),
    claim_id uuid NOT NULL REFERENCES claims(id) ON DELETE CASCADE,
    scenario_id text,
    status text NOT NULL DEFAULT 'dialing'
        CHECK (status IN ('dialing','in_progress','completed','no_answer','failed')),
    token_hash bytea NOT NULL UNIQUE,
    call_sid text UNIQUE,
    phone_hash bytea NOT NULL,
    phone_last4 text NOT NULL,
    ip_hash bytea NOT NULL,
    consent_at timestamptz NOT NULL,
    result jsonb,
    error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    ended_at timestamptz
);
CREATE INDEX investigations_created ON investigations (created_at);

CREATE TABLE call_events (
    id bigserial PRIMARY KEY,
    investigation_id uuid NOT NULL REFERENCES investigations(id) ON DELETE CASCADE,
    kind text NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX call_events_stream ON call_events (investigation_id, id);

-- slot is empty for single-valued fields, so a correction replaces the old value.
CREATE TABLE findings (
    id bigserial PRIMARY KEY,
    investigation_id uuid NOT NULL REFERENCES investigations(id) ON DELETE CASCADE,
    field text NOT NULL,
    slot text NOT NULL DEFAULT '',
    value text NOT NULL,
    certainty text NOT NULL CHECK (certainty IN ('confirmed','uncertain')),
    evidence text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (investigation_id, field, slot)
);

CREATE TABLE otp_requests (
    id bigserial PRIMARY KEY,
    phone_hash bytea NOT NULL,
    ip_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX otp_requests_created ON otp_requests (created_at);

-- +goose Down
DROP TABLE otp_requests, findings, call_events, investigations, claims, orgs;
