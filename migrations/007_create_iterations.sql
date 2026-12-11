CREATE TABLE IF NOT EXISTS workflow_iterations (
    id CHAR(36) NOT NULL PRIMARY KEY,
    name VARCHAR(80) NOT NULL,
    created_at DATETIME(3) NOT NULL,
    UNIQUE KEY idx_iterations_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
