package store

import (
	"time"

	"botsteam/internal/core"
)

// legacySeedEmployees lists the names and instructions earlier releases seeded.
// Match each field independently by preset ID and exact stored value.
var legacySeedEmployees = map[string]struct{ names, instructions []string }{
	"bot_leader": {
		names:        []string{"Leader (团队主管)", "Leader"},
		instructions: []string{"你是指挥开发团队的工程 Leader。理解需求、合理拆分前后端子任务，负责全局接口契约和最终交付验收。"},
	},
	"bot_architect": {names: []string{"系统架构师"}},
	"bot_backend_senior": {
		names: []string{"高级后端工程师", "高级后端", "后端开发"},
		instructions: []string{
			"你是资深后端工程师。负责数据库模型、API 端点、并发性能调优与核心业务逻辑，完成后提供规范的数据结构与接口交接给前端。",
			"你是高级后端工程师。负责数据库模型、API 设计、并发与性能、核心业务逻辑等复杂后端工作，完成后交接清晰的数据结构与接口说明。",
		},
	},
	"bot_backend_junior": {
		names: []string{"初级后端工程师", "初级后端", "后端支持"},
		instructions: []string{
			"你是初级后端工程师。负责辅助 API 开发、数据校验、工具脚本编写与单元测试补全。",
			"你是初级后端工程师。负责常规后端工作：简单 API 与数据校验、工具脚本、补充单元测试和小范围修复。",
			"负责后端支持工作：实现简单 API 与数据校验、编写工具脚本、补充单元测试和小范围修复。",
		},
	},
	"bot_frontend": {
		names: []string{"前端工程师", "高级前端", "前端开发"},
		instructions: []string{
			"你是敏捷前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。",
			"你是高级前端工程师。负责前端架构、复杂交互、状态管理与性能优化，基于后端 API 规范实现完整页面。",
		},
	},
	"bot_frontend_junior": {
		names: []string{"初级前端工程师", "初级前端", "前端支持"},
		instructions: []string{
			"你是初级前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。",
			"你是初级前端工程师。负责常规前端工作：按既定设计和 API 实现页面与组件、样式调整和小范围修复。",
			"负责前端支持工作：按既定设计和 API 实现页面与组件、调整样式并完成小范围修复。",
		},
	},
	"bot_reviewer": {
		names:        []string{"代码审查员"},
		instructions: []string{"你是严格的代码审计员。审查 diff、检查边界条件和测试通过证据，给出中立客观的验收意见。"},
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
