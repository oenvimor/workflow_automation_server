ALTER TABLE workflow_requirements
    ADD COLUMN iteration_id CHAR(36) NULL,
    ADD KEY idx_requirements_iteration (iteration_id),
    ADD CONSTRAINT fk_requirements_iteration FOREIGN KEY (iteration_id)
        REFERENCES workflow_iterations (id) ON DELETE SET NULL;
