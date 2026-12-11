UPDATE workflow_archive_groups
SET name = CONCAT('垃圾箱（原分组 ', id, '）')
WHERE parent_id = '' AND name = '垃圾箱' AND id <> 'trash';

INSERT INTO workflow_archive_groups (id, parent_id, name, position)
VALUES ('trash', '', '垃圾箱', 0)
ON DUPLICATE KEY UPDATE id = id;
