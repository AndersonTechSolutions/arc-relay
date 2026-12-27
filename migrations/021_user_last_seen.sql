-- When a user last authenticated to the MCP proxy or signed in through SSO.
-- NULL means never seen. Written at most once a minute per user.
ALTER TABLE users ADD COLUMN last_seen_at DATETIME;
