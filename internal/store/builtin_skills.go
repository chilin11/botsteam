package store

import (
	"botsteam/internal/core"
	"embed"
	"strings"
	"time"
)

// Built-in skills ship with the app: every Bot in every project can discover
// them on demand through skill_list/skill_read. They are read-only documents;
// their names are reserved so a project skill can never shadow them.
//
//go:embed builtin_skills/*.md
var builtinSkillFS embed.FS

var builtinSkillDefs = []struct{ name, description string }{
	{"computer-use", "Computer Use 桌面操作：截屏观察并操作 macOS 应用（点击/拖拽/滚动/输入/按键/打开应用）— desktop GUI automation, screenshot, click, type, keyboard"},
	{"browser-use", "Browser 浏览器操作：会话隔离的后台 Chromium，导航、AX 快照、UID 点击/填写/按键、网页截图、JavaScript、console 与 CDP；browser navigation accessibility snapshot screenshot click fill press keyboard evaluate"},
	{"imagegen", "图像生成与编辑：用设置中的默认图像模型生成图片、插画、海报、图标，参考图改图；image generation editing illustration photo banner icon GenerateImages"},
}

var builtinEpoch = time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)

func builtinSkillID(name string) string { return "builtin_" + strings.ReplaceAll(name, "-", "_") }

// BuiltinSkills returns the shipped skills, including bodies.
func BuiltinSkills() []core.Skill {
	out := make([]core.Skill, 0, len(builtinSkillDefs))
	for _, def := range builtinSkillDefs {
		body, err := builtinSkillFS.ReadFile("builtin_skills/" + def.name + ".md")
		if err != nil {
			continue
		}
		out = append(out, core.Skill{ID: builtinSkillID(def.name), Name: def.name, Description: def.description, Body: string(body),
			Revision: 1, Active: true, Builtin: true, CreatedAt: builtinEpoch, UpdatedAt: builtinEpoch})
	}
	return out
}

// IsBuiltinSkillName reports a reserved shipped skill name.
func IsBuiltinSkillName(name string) bool {
	for _, def := range builtinSkillDefs {
		if def.name == name {
			return true
		}
	}
	return false
}

func builtinSkill(key string) *core.Skill {
	for _, k := range BuiltinSkills() {
		if k.Name == key || k.ID == key {
			skill := k
			return &skill
		}
	}
	return nil
}

func isBuiltinSkillID(key string) bool {
	for _, def := range builtinSkillDefs {
		if builtinSkillID(def.name) == key {
			return true
		}
	}
	return false
}
