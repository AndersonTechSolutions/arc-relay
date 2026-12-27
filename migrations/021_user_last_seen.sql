-- When a user last authenticated to the MCP proxy or signed in through SSO.
-- NULL means never seen. Written at most once a minute per user.
ALTER TABLE users ADD COLUMN last_seen_at DATETIME;
-- Set when an admin disables a person (multi-mode retire). A disabled user
-- cannot authenticate with any credential: API keys, OAuth tokens, SSO
-- sign-in or the OAuth code/refresh exchange. Credentials are blocked, not
-- deleted, so clearing it restores them.
ALTER TABLE users ADD COLUMN disabled_at DATETIME;
