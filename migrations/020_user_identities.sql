-- External identities (e.g. Keycloak sub) linked to Relay users for the
-- multi-user employee connector. disabled_at keeps the row so a retired
-- subject is denied instead of looking unknown.
CREATE TABLE IF NOT EXISTS user_identities (
    provider    TEXT NOT NULL,
    subject     TEXT NOT NULL,
    email       TEXT NOT NULL,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    disabled_at DATETIME,
    PRIMARY KEY (provider, subject)
);
CREATE INDEX IF NOT EXISTS idx_user_identities_user ON user_identities(user_id);
