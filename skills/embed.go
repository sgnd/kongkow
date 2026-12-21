// Package skills holds the agent skill that ships inside the binary.
package skills

import _ "embed"

// Kongkow is skills/kongkow/SKILL.md. `kongkow agent skill install` writes it.
//
//go:embed kongkow/SKILL.md
var Kongkow string
