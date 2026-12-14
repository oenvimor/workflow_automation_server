package mysql

import "time"

// These persistence models keep MySQL-specific column details out of the domain layer.
type taskRecord struct {
	ID                     string         `gorm:"type:char(36);primaryKey"`
	Title                  string         `gorm:"type:varchar(200);not null"`
	RepositoryPath         string         `gorm:"type:text;not null"`
	Description            string         `gorm:"type:mediumtext;not null"`
	ImplementationApproach string         `gorm:"type:mediumtext"`
	Phase                  string         `gorm:"type:varchar(32);not null"`
	Status                 string         `gorm:"type:varchar(32);not null;index:idx_tasks_status"`
	CodexThreadID          *string        `gorm:"type:varchar(255)"`
	Result                 map[string]any `gorm:"column:result_json;type:json;not null;serializer:json"`
	ArchiveGroupID         *string        `gorm:"type:char(36);index:idx_tasks_archive_group"`
	ArchivedAt             *time.Time     `gorm:"type:datetime(3);index:idx_tasks_archived"`
	ArchivedStatus         *string        `gorm:"type:varchar(32)"`
	CreatedAt              time.Time      `gorm:"type:datetime(3);not null"`
	UpdatedAt              time.Time      `gorm:"type:datetime(3);not null;index:idx_tasks_updated"`
}

func (taskRecord) TableName() string { return "workflow_tasks" }

type approvalRecord struct {
	ID        string    `gorm:"type:char(36);primaryKey"`
	TaskID    string    `gorm:"type:char(36);not null;index:idx_approval_task_status,priority:1"`
	Phase     string    `gorm:"type:varchar(32);not null"`
	Type      string    `gorm:"type:varchar(32);not null"`
	Status    string    `gorm:"type:varchar(32);not null;index:idx_approval_task_status,priority:2"`
	Reason    string    `gorm:"type:text;not null"`
	Comment   string    `gorm:"type:mediumtext;not null"`
	CreatedAt time.Time `gorm:"type:datetime(3);not null"`
	UpdatedAt time.Time `gorm:"type:datetime(3);not null"`
}

func (approvalRecord) TableName() string { return "workflow_approvals" }

type eventRecord struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement"`
	TaskID    string    `gorm:"type:char(36);not null;index:idx_events_task_created,priority:1"`
	Kind      string    `gorm:"type:varchar(32);not null"`
	Message   string    `gorm:"type:text;not null"`
	CreatedAt time.Time `gorm:"type:datetime(3);not null;index:idx_events_task_created,priority:2"`
}

func (eventRecord) TableName() string { return "workflow_events" }

type sessionLockRecord struct {
	TaskID      string    `gorm:"type:char(36);primaryKey"`
	Environment string    `gorm:"type:varchar(24);not null"`
	ExpiresAt   time.Time `gorm:"type:datetime(3);not null;index:idx_session_locks_expires"`
	UpdatedAt   time.Time `gorm:"type:datetime(3);not null"`
}

func (sessionLockRecord) TableName() string { return "workflow_session_locks" }

type migrationRecord struct {
	Version   int       `gorm:"primaryKey;autoIncrement:false"`
	AppliedAt time.Time `gorm:"type:datetime(3);not null"`
}

func (migrationRecord) TableName() string { return "workflow_schema_migrations" }

type archiveGroupRecord struct {
	ID       string `gorm:"type:char(36);primaryKey"`
	ParentID string `gorm:"type:char(36);not null;uniqueIndex:idx_archive_group_name,priority:1"`
	Name     string `gorm:"type:varchar(80);not null;uniqueIndex:idx_archive_group_name,priority:2"`
	Position int    `gorm:"not null;default:0"`
}

func (archiveGroupRecord) TableName() string { return "workflow_archive_groups" }
