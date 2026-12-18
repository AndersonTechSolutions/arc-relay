CREATE TABLE IF NOT EXISTS employee_retirements (
    user_id TEXT PRIMARY KEY,
    registration TEXT NOT NULL,
    retired_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
