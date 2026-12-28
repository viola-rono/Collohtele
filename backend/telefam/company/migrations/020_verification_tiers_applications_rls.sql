-- Telefam Migration 020: Identity Verification Tiers, Applications, Payment Intents,
-- Admin Tier Pricing Audits, and Webhook Idempotency with Forced RLS.
--
-- Security invariants:
--   1. All monetary amounts stored strictly as integer minor units (KES minor = KES * 100).
--   2. Tier prices are admin-controlled and versioned with immutable audit logs.
--   3. Applications store immutable snapshots of tier version and display price at start/checkout.
--   4. Paid tiers transition to 'awaiting_documents' ONLY via verified Paystack/PayPal webhooks.
--   5. Basic tier is free and never expires; Creator/Pro expiry starts only on approval.
--   6. Every table enforces ENABLE + FORCE ROW LEVEL SECURITY keyed to
--      telefam.current_user_id / telefam.is_server_role (same convention as migration 019).

CREATE TABLE IF NOT EXISTS verification_tiers (
    code                        TEXT PRIMARY KEY CHECK (code IN ('basic', 'creator', 'pro')),
    label                       TEXT NOT NULL,
    badge_color                 TEXT NOT NULL CHECK (badge_color IN ('grey', 'red', 'gold')),
    is_free                     BOOLEAN NOT NULL DEFAULT FALSE,
    never_expires               BOOLEAN NOT NULL DEFAULT FALSE,
    is_popular                  BOOLEAN NOT NULL DEFAULT FALSE,
    perks                       TEXT[] NOT NULL DEFAULT '{}',
    monthly_kes_minor           BIGINT NOT NULL DEFAULT 0 CHECK (monthly_kes_minor >= 0),
    annual_kes_minor            BIGINT NOT NULL DEFAULT 0 CHECK (annual_kes_minor >= 0),
    is_active                   BOOLEAN NOT NULL DEFAULT TRUE,
    version                     BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_admin_id         TEXT NOT NULL DEFAULT 'system_seed',
    updated_at_ms               BIGINT NOT NULL DEFAULT 0
);

INSERT INTO verification_tiers (
    code, label, badge_color, is_free, never_expires, is_popular, perks,
    monthly_kes_minor, annual_kes_minor, is_active, version, updated_by_admin_id, updated_at_ms
) VALUES
    ('basic',   'Basic',   'grey', TRUE,  TRUE,  FALSE,
     ARRAY['Verified Badge', 'More Trust', 'Profile Protection'], 0, 0, TRUE, 1, 'system_seed', 0),
    ('creator', 'Creator', 'red',  FALSE, FALSE, TRUE,
     ARRAY['Verified Badge', 'Priority Support', 'Monetization Access', 'Advanced Features'], 49900, 299900, TRUE, 1, 'system_seed', 0),
    ('pro',     'Pro',     'gold', FALSE, FALSE, FALSE,
     ARRAY['Verified Badge', 'Priority Support', 'Monetization Access', 'Advanced Features', 'Exclusive Perks'], 99900, 599900, TRUE, 1, 'system_seed', 0)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE IF NOT EXISTS verification_tier_audit_logs (
    audit_id          TEXT PRIMARY KEY,
    tier_code         TEXT NOT NULL REFERENCES verification_tiers (code),
    admin_id          TEXT NOT NULL,
    old_version       BIGINT NOT NULL,
    new_version       BIGINT NOT NULL,
    old_monthly_kes_minor BIGINT NOT NULL DEFAULT 0,
    new_monthly_kes_minor BIGINT NOT NULL DEFAULT 0,
    old_annual_kes_minor  BIGINT NOT NULL DEFAULT 0,
    new_annual_kes_minor  BIGINT NOT NULL DEFAULT 0,
    reason            TEXT NOT NULL DEFAULT '',
    created_at_ms     BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_verification_tier_audits_tier
    ON verification_tier_audit_logs (tier_code, created_at_ms DESC);

CREATE TABLE IF NOT EXISTS verification_applications (
    application_id      TEXT PRIMARY KEY,
    user_id             UUID NOT NULL REFERENCES telefam_users(id) ON DELETE CASCADE,
    tier_code           TEXT NOT NULL REFERENCES verification_tiers (code),
    badge_color         TEXT NOT NULL DEFAULT 'none',
    billing_cycle       TEXT NOT NULL DEFAULT 'none'
                        CHECK (billing_cycle IN ('none', 'monthly', 'annual')),
    status              TEXT NOT NULL DEFAULT 'draft'
                        CHECK (status IN ('draft', 'awaiting_payment', 'awaiting_documents',
                                          'under_review', 'manual_review', 'approved',
                                          'rejected', 'expired', 'cancelled')),
    payment_settled     BOOLEAN NOT NULL DEFAULT FALSE,
    tier_version_snap   BIGINT NOT NULL DEFAULT 1,
    display_currency    TEXT NOT NULL DEFAULT 'KES',
    display_formatted   TEXT NOT NULL DEFAULT 'Free',
    doc_type            TEXT NOT NULL DEFAULT '',
    ai_decision         TEXT NOT NULL DEFAULT '',
    ai_summary          TEXT NOT NULL DEFAULT '',
    rejection_reason    TEXT NOT NULL DEFAULT '',
    retry_count         INTEGER NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
    auto_renew          BOOLEAN NOT NULL DEFAULT FALSE,
    country_iso         TEXT NOT NULL DEFAULT '',
    submitted_at_ms     BIGINT NOT NULL DEFAULT 0,
    approved_at_ms      BIGINT NOT NULL DEFAULT 0,
    expires_at_ms       BIGINT NOT NULL DEFAULT 0,
    created_at_ms       BIGINT NOT NULL,
    updated_at_ms       BIGINT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_verification_apps_user
    ON verification_applications (user_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_verification_apps_status
    ON verification_applications (status, updated_at_ms DESC);

CREATE TABLE IF NOT EXISTS user_verification_states (
    user_id             UUID PRIMARY KEY REFERENCES telefam_users(id) ON DELETE CASCADE,
    verification_tier   TEXT NOT NULL DEFAULT 'none'
                        CHECK (verification_tier IN ('none', 'basic', 'creator', 'pro')),
    badge_color         TEXT NOT NULL DEFAULT 'none',
    application_id      TEXT NULL REFERENCES verification_applications (application_id) ON DELETE SET NULL,
    billing_cycle       TEXT NOT NULL DEFAULT 'none'
                        CHECK (billing_cycle IN ('none', 'monthly', 'annual')),
    auto_renew          BOOLEAN NOT NULL DEFAULT FALSE,
    never_expires       BOOLEAN NOT NULL DEFAULT FALSE,
    approved_at_ms      BIGINT NOT NULL DEFAULT 0,
    expires_at_ms       BIGINT NOT NULL DEFAULT 0,
    updated_at_ms       BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS verification_payment_intents (
    intent_id           TEXT PRIMARY KEY,
    application_id      TEXT NOT NULL REFERENCES verification_applications (application_id) ON DELETE CASCADE,
    owner_user_id       UUID NOT NULL REFERENCES telefam_users(id) ON DELETE CASCADE,
    intent_kind         TEXT NOT NULL DEFAULT 'initial' CHECK (intent_kind IN ('initial', 'renew')),
    reference           TEXT NOT NULL UNIQUE,
    idempotency_key     TEXT NOT NULL DEFAULT '',
    tier_code           TEXT NOT NULL,
    tier_version        BIGINT NOT NULL DEFAULT 1,
    billing_cycle       TEXT NOT NULL DEFAULT 'monthly',
    expected_kes_minor  BIGINT NOT NULL DEFAULT 0 CHECK (expected_kes_minor >= 0),
    display_currency    TEXT NOT NULL DEFAULT 'KES',
    display_formatted   TEXT NOT NULL DEFAULT '',
    settlement_currency TEXT NOT NULL DEFAULT 'KES',
    settlement_minor    BIGINT NOT NULL DEFAULT 0 CHECK (settlement_minor >= 0),
    settlement_formatted TEXT NOT NULL DEFAULT '',
    provider            TEXT NOT NULL CHECK (provider IN ('paystack', 'paypal')),
    provider_order_id   TEXT NOT NULL DEFAULT '',
    checkout_url        TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'pending'
                        CHECK (status IN ('pending', 'completed', 'failed', 'expired')),
    created_at_ms       BIGINT NOT NULL,
    expires_at_ms       BIGINT NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_verification_intents_idem
    ON verification_payment_intents (owner_user_id, idempotency_key)
    WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS idx_verification_intents_app
    ON verification_payment_intents (application_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_verification_intents_ref
    ON verification_payment_intents (reference);

CREATE TABLE IF NOT EXISTS verification_webhook_events (
    event_key           TEXT PRIMARY KEY,
    provider            TEXT NOT NULL DEFAULT '',
    reference           TEXT NOT NULL DEFAULT '',
    intent_id           TEXT NULL,
    received_at_ms      BIGINT NOT NULL
);

-- ---------------------------------------------------------------------------
-- Row Level Security (ENABLE + FORCE on every table)
-- ---------------------------------------------------------------------------

ALTER TABLE verification_tiers ENABLE ROW LEVEL SECURITY;
ALTER TABLE verification_tiers FORCE ROW LEVEL SECURITY;
ALTER TABLE verification_tier_audit_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE verification_tier_audit_logs FORCE ROW LEVEL SECURITY;
ALTER TABLE verification_applications ENABLE ROW LEVEL SECURITY;
ALTER TABLE verification_applications FORCE ROW LEVEL SECURITY;
ALTER TABLE user_verification_states ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_verification_states FORCE ROW LEVEL SECURITY;
ALTER TABLE verification_payment_intents ENABLE ROW LEVEL SECURITY;
ALTER TABLE verification_payment_intents FORCE ROW LEVEL SECURITY;
ALTER TABLE verification_webhook_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE verification_webhook_events FORCE ROW LEVEL SECURITY;

-- Tiers: public read, server/admin-only write
CREATE POLICY verification_tiers_read ON verification_tiers
    FOR SELECT USING (TRUE);
CREATE POLICY verification_tiers_server_write ON verification_tiers
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');

CREATE POLICY verification_tier_audit_server_only ON verification_tier_audit_logs
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');

-- Applications & states: owner-read; server-role writes for status/payment/approval integrity
CREATE POLICY verification_apps_owner_read ON verification_applications
    FOR SELECT USING (
        user_id = NULLIF(current_setting('telefam.current_user_id', true), '')::UUID
        OR current_setting('telefam.is_server_role', true) = 'true'
    );
CREATE POLICY verification_apps_server_write ON verification_applications
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');

CREATE POLICY verification_states_owner_read ON user_verification_states
    FOR SELECT USING (
        user_id = NULLIF(current_setting('telefam.current_user_id', true), '')::UUID
        OR current_setting('telefam.is_server_role', true) = 'true'
    );
CREATE POLICY verification_states_server_write ON user_verification_states
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');

CREATE POLICY verification_intents_owner_read ON verification_payment_intents
    FOR SELECT USING (
        owner_user_id = NULLIF(current_setting('telefam.current_user_id', true), '')::UUID
        OR current_setting('telefam.is_server_role', true) = 'true'
    );
CREATE POLICY verification_intents_server_write ON verification_payment_intents
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');

CREATE POLICY verification_webhooks_server_only ON verification_webhook_events
    FOR ALL USING (current_setting('telefam.is_server_role', true) = 'true')
    WITH CHECK (current_setting('telefam.is_server_role', true) = 'true');
