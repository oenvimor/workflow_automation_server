package migrations

import _ "embed"

//go:embed 005_create_requirements.sql
var CreateRequirements string
