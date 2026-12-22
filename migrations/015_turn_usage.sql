CREATE TABLE IF NOT EXISTS codex_turn_usage (
 id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
 task_id CHAR(36) NOT NULL,
 thread_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
 turn_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
 detail JSON NOT NULL,
 updated_at DATETIME(3) NOT NULL,
 UNIQUE KEY uq_usage_turn(thread_id,turn_id),
 KEY idx_usage_task(task_id,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4
