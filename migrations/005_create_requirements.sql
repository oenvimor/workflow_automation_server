CREATE TABLE IF NOT EXISTS workflow_requirements (
    id CHAR(36) NOT NULL PRIMARY KEY,
    title VARCHAR(200) NOT NULL,
    body MEDIUMTEXT NOT NULL,
    source_url VARCHAR(2048) NOT NULL,
    priority VARCHAR(16) NOT NULL,
    due_date DATE NULL,
    archived_at DATETIME(3) NULL,
    task_id CHAR(36) NULL,
    created_at DATETIME(3) NOT NULL,
    updated_at DATETIME(3) NOT NULL,
    UNIQUE KEY idx_requirements_task (task_id),
    KEY idx_requirements_list (archived_at, updated_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
