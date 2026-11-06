package store

import (
	"time"

	"botsteam/internal/core"
)

// legacySeedEmployees lists the names and instructions earlier releases seeded.
// Rows still holding these exact values were never edited by the user, so they
// are moved to the current defaults; customised values are left untouched.
var legacySeedEmployees = map[string]struct{ names, instructions []string }{
	"bot_leader":    {names: []string{"Leader (团队主管)"}},
	"bot_architect": {names: []string{"系统架构师"}},
	"bot_backend_senior": {
		names:        []string{"高级后端工程师"},
		instructions: []string{"你是资深后端工程师。负责数据库模型、API 端点、并发性能调优与核心业务逻辑，完成后提供规范的数据结构与接口交接给前端。"},
	},
	"bot_backend_junior": {
		names:        []string{"初级后端工程师"},
		instructions: []string{"你是初级后端工程师。负责辅助 API 开发、数据校验、工具脚本编写与单元测试补全。"},
	},
	"bot_frontend": {
		names:        []string{"前端工程师"},
		instructions: []string{"你是敏捷前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。"},
	},
	"bot_frontend_junior": {
		names:        []string{"初级前端工程师"},
		instructions: []string{"你是初级前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。"},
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
