// Package trace holds the agent skill, which the git-trace command installs.
package trace

import _ "embed"

//go:embed skills/trace/SKILL.md
var Skill []byte
