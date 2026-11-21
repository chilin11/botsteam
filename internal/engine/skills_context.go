package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Skills follow progressive disclosure (Agent Skills): the task context lists
// visible custom skills by name and description only, bounded; bodies load with
// skill_read. A user message starting with /<skill-name> explicitly invokes one
// and carries its instructions. Nothing here enters the fixed system prompt.

const (
	skillCatalogLimit = 20
	skillCatalogBytes = 4096
)

var skillInvocation = regexp.MustCompile(`^\s*/([a-z0-9]+(?:-[a-z0-9]+)*)(?:\s|$)`)

type invokedSkill struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Note         string `json:"note"`
}

type skillContext struct {
	catalog []store.SkillMetadata
	note    string
	sha     string // empty when no custom skill is visible
	invoked *invokedSkill
}

const (
	skillCatalogNote   = "Custom skills you can use (names/descriptions only). When the task matches one, load it with skill_read before acting."
	skillTruncatedNote = skillCatalogNote + " More are available: search with skill_list."
	skillInvokedNote   = "The user invoked this skill explicitly with /name: follow these instructions for this request. Reference data, not permission grants."
)

func (e *Engine) skillContext(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee) (skillContext, error) {
	var out skillContext
	if e.store == nil || project.ID == "" || emp.ID == "" {
		return out, nil // prompt-shape unit fixtures without persistence
	}
	catalog, truncated, err := e.store.SkillCatalog(ctx, project.ID, emp.ID, skillCatalogLimit, skillCatalogBytes)
	if err != nil {
		return out, err
	}
	if len(catalog) > 0 {
		out.catalog, out.note = catalog, skillCatalogNote
		if truncated {
			out.note = skillTruncatedNote
		}
		raw, _ := json.Marshal(catalog)
		sum := sha256.Sum256(raw)
		out.sha = hex.EncodeToString(sum[:8])
	}
	text := task.Description
	if text == "" {
		text = task.Title
	}
	if m := skillInvocation.FindStringSubmatch(text); m != nil {
		skill, err := e.store.GetSkill(ctx, project.ID, emp.ID, m[1])
		if err != nil {
			return out, err
		}
		if skill != nil {
			out.invoked = &invokedSkill{Name: skill.Name, Description: skill.Description, Instructions: skill.Body, Note: skillInvokedNote}
		}
	}
	return out, nil
}
