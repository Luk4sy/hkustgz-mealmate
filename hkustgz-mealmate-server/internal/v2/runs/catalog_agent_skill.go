package runs

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"strings"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

// CatalogAgentSkillVersion is the expected version of the embedded document.
const CatalogAgentSkillVersion = "1.0.0"

const catalogAgentSkillHeader = "---\nname: mealmate-catalog-agent\nversion: " + CatalogAgentSkillVersion + "\n---\n"

//go:embed skills/mealmate-catalog-agent/SKILL.md
var catalogAgentSkill string

// CatalogAgentSkillSHA256 identifies the exact document sent in the instruction.
func CatalogAgentSkillSHA256() string {
	digest := sha256.Sum256([]byte(catalogAgentSkill))
	return hex.EncodeToString(digest[:])
}

// WithCatalogAgentSkill appends the verified document to the Catalog instruction.
func WithCatalogAgentSkill(config rt.Config) (rt.Config, error) {
	body, ok := strings.CutPrefix(catalogAgentSkill, catalogAgentSkillHeader)
	if !ok || strings.TrimSpace(body) == "" {
		return config, errors.New("invalid embedded Catalog Agent Skill")
	}
	combined := catalogAgentInstruction + "\n\n" + catalogAgentSkill
	if config.Instruction == combined {
		return config, nil
	}
	if config.Instruction != catalogAgentInstruction {
		return config, errors.New("Catalog Agent Skill requires the Catalog instruction")
	}
	config.Instruction = combined
	return config, nil
}
