ALTER TABLE workflow_requirements
    ADD COLUMN ding_talk_url VARCHAR(2048) NOT NULL DEFAULT '',
    ADD COLUMN images_json JSON NULL,
    MODIFY COLUMN due_date DATETIME NULL;
