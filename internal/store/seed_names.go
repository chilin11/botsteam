package store

import (
	"database/sql"
	"errors"
	"time"

	"botsteam/internal/core"
)

// legacySeedEmployees lists the names and instructions earlier releases seeded.
// Match each field independently by preset ID and exact stored value, so a
// user-edited name or instruction is never replaced.
var legacySeedEmployees = map[string]struct{ names, instructions []string }{
	"bot_leader": {
		names: []string{"Leader (团队主管)", "Leader", "协调员"},
		instructions: []string{
			"你是指挥开发团队的工程 Leader。理解需求、合理拆分前后端子任务，负责全局接口契约和最终交付验收。",
			"协调团队交付：理解需求，拆分前后端子任务并安排交接，核对全局接口契约，完成最终交付验收。",
			"协调团队交付：理解需求，按成员职责拆分任务并安排交接，核对跨模块接口契约，完成最终验收。",
		},
	},
	"bot_architect": {
		names: []string{"系统架构师", "架构师"},
		instructions: []string{
			"你是资深系统架构师。负责系统级技术选型、架构设计、模块边界定义与核心数据流规划，指导前后端团队实现。",
			"负责技术方案：技术选型、模块边界、跨模块接口契约、数据模型与迁移设计。\n\n先给出简短可执行的方案或契约（涉及的文件、接口、数据结构），让前端、后端据此并行实现；只有被明确分派时才写实现代码。",
		},
	},
	"bot_designer": {instructions: []string{
		"负责需求规划与界面设计：澄清范围和验收标准，设计用户流程、页面布局、视觉样式与交互状态。\n\n需求模糊时先查看现状，写出简短方案（范围、流程、验收标准）；界面工作直接修改分配给你的标记与样式文件；没有指定其他集成检查负责人时，用 Browser 截图检查实际效果。不负责业务逻辑、数据和接口。",
		"负责需求规划与界面设计：澄清范围和验收标准，设计用户流程、页面布局、视觉样式与交互状态。\n\n需求模糊时先查看现状，写出简短方案（范围、流程、验收标准）；界面工作直接修改分配给你的标记与样式文件。不负责业务逻辑、数据和接口。",
		"流程、信息层级或交互状态未定时给出设计与验收标准；可直接交付视觉改动，状态逻辑和数据对接归前端。\n\n只要方案时，给出影响实现的具体决定。需要视觉成品时，直接修改分配的标记与样式，用实际界面核对效果；不替开发实现业务逻辑和接口。",
	}},
	"bot_tester": {instructions: []string{
		"负责验证：运行现有测试与构建、复现报告的问题、用浏览器做端到端检查，是团队默认的集成检查负责人；只报告结果与原因，不修改项目代码。\n\n每个失败写明测试或步骤、实际错误和最可能的出错位置（路径:行）；临时脚本和数据放在系统临时目录并清理，不安装新的测试框架、不扩大测试范围。",
		"负责验证：复现问题、运行现有测试与构建，或检查跨模块和浏览器流程；只报告结果，不修改项目代码。\n\n报告失败时写明复现步骤、实际错误，以及有证据支持的出错位置。临时脚本和数据放在系统临时目录并清理，不安装新的测试框架。",
	}},
	"bot_backend_senior": {
		names: []string{"高级后端工程师", "高级后端", "后端开发", "进阶后端"},
		instructions: []string{
			"你是资深后端工程师。负责数据库模型、API 端点、并发性能调优与核心业务逻辑，完成后提供规范的数据结构与接口交接给前端。",
			"你是高级后端工程师。负责数据库模型、API 设计、并发与性能、核心业务逻辑等复杂后端工作，完成后交接清晰的数据结构与接口说明。",
			"负责数据库模型、API 设计、并发与性能、核心业务逻辑等后端开发工作，完成后交接清晰的数据结构与接口说明。",
		},
	},
	"bot_frontend": {
		names: []string{"前端工程师", "高级前端", "前端开发", "进阶前端"},
		instructions: []string{
			"你是敏捷前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。",
			"你是高级前端工程师。负责前端架构、复杂交互、状态管理与性能优化，基于后端 API 规范实现完整页面。",
			"负责前端架构、复杂交互、状态管理与性能优化，基于后端 API 规范实现完整页面。",
		},
	},
	"bot_reviewer": {
		names: []string{"代码审查员", "代码审查"},
		instructions: []string{
			"你是严格的代码审计员。审查 diff、检查边界条件和测试通过证据，给出中立客观的验收意见。",
			"你是代码审查员。审查 diff、边界条件和测试证据，给出客观的验收意见。",
		},
	},
}

func (s *Store) renameLegacySeedEmployees(defaults []core.Employee) error {
	now := time.Now().UTC()
	for _, emp := range defaults {
		legacy, ok := legacySeedEmployees[emp.ID]
		if !ok {
			continue
		}
		for _, old := range legacy.names {
			if _, err := s.db.Exec(`UPDATE employees SET name = ?, updated_at = ? WHERE id = ? AND name = ?`, emp.Name, now, emp.ID, old); err != nil {
				return err
			}
		}
		for _, old := range legacy.instructions {
			if _, err := s.db.Exec(`UPDATE employees SET instructions = ?, updated_at = ? WHERE id = ? AND instructions = ?`, emp.Instructions, now, emp.ID, old); err != nil {
				return err
			}
		}
	}
	return nil
}

// A former preset may be removed only when its settings are still factory
// values. Keep ambiguous configurations (including an explicitly selected
// model or tool set), even when the name and instructions look untouched.
const untouchedSeedSettings = `provider_id = '' AND model_id = '' AND dispatch_focus = '' AND tool_capabilities = 'null'
	AND auto_compact = 1 AND compact_threshold = 75 AND disabled = 0 AND service_tier = 'auto'`

// These configurations store member IDs in Go-serialized JSON. A literal ID
// anywhere in them is enough reason to keep the profile, not to rewrite them.
const noSavedSeedReferences = `NOT EXISTS (SELECT 1 FROM workflows WHERE instr(steps_json, '"' || employees.id || '"') > 0)
	AND NOT EXISTS (SELECT 1 FROM loop_jobs WHERE instr(config_json, '"' || employees.id || '"') > 0)
	AND NOT EXISTS (SELECT 1 FROM conversation_model_settings WHERE instr(models_json, '"' || employees.id || '"') > 0)`

type mergedSeed struct {
	id, into, role, avatar string
	profiles               map[string]string // exact name → instruction from the same release
}

var mergedSeedEmployees = []mergedSeed{
	{"bot_frontend_junior", "bot_frontend", "frontend", "📱", map[string]string{
		"前端开发":    "负责常规前端开发：按既定设计和 API 实现页面与组件、调整样式并完成小范围修复。",
		"前端支持":    "负责前端支持工作：按既定设计和 API 实现页面与组件、调整样式并完成小范围修复。",
		"初级前端":    "你是初级前端工程师。负责常规前端工作：按既定设计和 API 实现页面与组件、样式调整和小范围修复。",
		"初级前端工程师": "你是初级前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。",
	}},
	{"bot_backend_junior", "bot_backend_senior", "backend", "⚙️", map[string]string{
		"后端开发":    "负责常规后端开发：实现简单 API 与数据校验、编写工具脚本、补充单元测试和小范围修复。",
		"后端支持":    "负责后端支持工作：实现简单 API 与数据校验、编写工具脚本、补充单元测试和小范围修复。",
		"初级后端":    "你是初级后端工程师。负责常规后端工作：简单 API 与数据校验、工具脚本、补充单元测试和小范围修复。",
		"初级后端工程师": "你是初级后端工程师。负责辅助 API 开发、数据校验、工具脚本编写与单元测试补全。",
	}},
}

// retireMergedSeedEmployees removes each merged preset once. Its own experience
// (employee memories and private skills without a name clash) moves to the Bot
// that now owns the responsibility; task, run and handoff history is untouched,
// exactly as when the user deletes a Bot.
func (s *Store) retireMergedSeedEmployees() error {
	for _, m := range mergedSeedEmployees {
		if err := s.retireMergedSeed(m); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) retireMergedSeed(m mergedSeed) error {
	id, into := m.id, m.into
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var retired int
	if err = tx.QueryRow(`SELECT count(*) FROM retired_seed_employees WHERE id = ?`, id).Scan(&retired); err != nil || retired > 0 {
		return err
	}
	var name, instructions string
	err = tx.QueryRow(`SELECT name, instructions FROM employees WHERE id = ? AND role = ? AND avatar = ?
		AND task_level = 'junior' AND thinking_level = 'low' AND `+untouchedSeedSettings+`
		AND EXISTS (SELECT 1 FROM employees WHERE id = ?)
		AND `+noSavedSeedReferences+`
		AND NOT EXISTS (SELECT 1 FROM projects WHERE leader_employee_id = employees.id OR (default_employee_id = employees.id AND id LIKE 'direct\_%' ESCAPE '\'))
		AND NOT EXISTS (SELECT 1 FROM tasks WHERE assigned_employee_id = employees.id AND status NOT IN ('completed','failed','cancelled','interrupted'))
		AND NOT EXISTS (SELECT 1 FROM skills a JOIN skills b ON ifnull(a.project_id,'') = ifnull(b.project_id,'') AND a.name = b.name
			WHERE a.employee_id = employees.id AND b.employee_id = ?)`, id, m.role, m.avatar, into, into).Scan(&name, &instructions)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old, ok := m.profiles[name]; err == nil && ok && instructions == old {
		if _, err = tx.Exec(`UPDATE memories SET employee_id = ? WHERE employee_id = ?`, into, id); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE skills SET employee_id = ? WHERE employee_id = ?`, into, id); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE projects SET default_employee_id = ? WHERE default_employee_id = ? AND id NOT LIKE 'direct\_%' ESCAPE '\'`, into, id); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM employees WHERE id = ?`, id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT OR IGNORE INTO retired_seed_employees (id) VALUES (?)`, id); err != nil {
		return err
	}
	return tx.Commit()
}
