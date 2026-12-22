CREATE TABLE IF NOT EXISTS codex_thread_usage_checkpoint (
 thread_id VARCHAR(191) COLLATE utf8mb4_bin PRIMARY KEY,
 task_id CHAR(36) NOT NULL,
 snapshot JSON NOT NULL,
 updated_at DATETIME(3) NOT NULL,
 KEY idx_usage_thread_task(task_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
