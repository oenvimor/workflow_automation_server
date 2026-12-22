package migrations

import _ "embed"

//go:embed 005_create_requirements.sql
var CreateRequirements string

//go:embed 006_requirement_content.sql
var AddRequirementContent string

//go:embed 007_create_iterations.sql
var CreateIterations string

//go:embed 008_link_requirement_iterations.sql
var LinkRequirementIterations string

//go:embed 009_requirement_rich_content.sql
var AddRequirementRichContent string

//go:embed 010_archive_trash.sql
var CreateArchiveTrash string

//go:embed 014_requirement_ding_talk_project_url.sql
var AddDingTalkProjectURL string

//go:embed 015_turn_usage.sql
var CreateTurnUsage string

//go:embed 015_thread_checkpoint.sql
var CreateThreadCheckpoint string
