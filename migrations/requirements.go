package migrations

import _ "embed"

//go:embed 005_create_requirements.sql
var CreateRequirements string

//go:embed 006_requirement_content.sql
var AddRequirementContent string
