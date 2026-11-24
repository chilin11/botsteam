package store

import "botsteam/internal/core"

// PresetCopy is display metadata, not a second set of executable instructions.
// The Chinese instruction is also the exact, existing seed; changing the UI
// locale never changes the employee row or the content delivered to a model.
type PresetCopy struct {
	Summary      localePair `json:"summary"`
	Instructions localePair `json:"instructions"`
}

type localePair struct {
	ZH string `json:"zh"`
	EN string `json:"en"`
}

var roleCopy = map[string]PresetCopy{
	"bot_leader": {
		Summary:      localePair{"梳理需求、安排分工并验收团队交付。", "Clarifies requirements, coordinates the work and checks the team's delivery."},
		Instructions: localePair{"协调团队交付：理解需求，拆分前后端子任务并安排交接，核对全局接口契约，完成最终交付验收。", "Coordinate the team's delivery: clarify requirements, divide frontend and backend work, and arrange handoffs. Check that the interfaces agree across components and verify the final delivery against the requirements."},
	},
	"bot_architect": {
		Summary:      localePair{"选择技术方案，划清模块边界，设计核心数据流。", "Chooses the technical approach, defines module boundaries and designs core data flows."},
		Instructions: localePair{"你是资深系统架构师。负责系统级技术选型、架构设计、模块边界定义与核心数据流规划，指导前后端团队实现。", "As a senior systems architect, choose technologies for the system, design its architecture, define module boundaries and plan the core data flows. Guide the frontend and backend teams through implementation."},
	},
	"bot_backend_senior": {
		Summary:      localePair{"设计数据模型和 API，处理并发、性能与核心业务逻辑。", "Designs data models and APIs, and handles concurrency, performance and core business logic."},
		Instructions: localePair{"负责数据库模型、API 设计、并发与性能、核心业务逻辑等后端开发工作，完成后交接清晰的数据结构与接口说明。", "Develop the backend, including database models, API design, concurrency, performance and core business logic. Hand off clear descriptions of the resulting data structures and interfaces."},
	},
	"bot_backend_junior": {
		Summary:      localePair{"实现常规 API、数据校验、脚本和单元测试。", "Implements routine APIs, input validation, utility scripts and unit tests."},
		Instructions: localePair{"负责常规后端开发：实现简单 API 与数据校验、编写工具脚本、补充单元测试和小范围修复。", "Handle routine backend development: implement straightforward APIs and data validation, write utility scripts, add unit tests and make targeted fixes."},
	},
	"bot_frontend": {
		Summary:      localePair{"设计前端架构，处理复杂交互、状态管理与性能。", "Designs frontend architecture and handles complex interactions, state and performance."},
		Instructions: localePair{"负责前端架构、复杂交互、状态管理与性能优化，基于后端 API 规范实现完整页面。", "Design the frontend architecture, implement complex interactions, manage application state and optimize performance. Build complete pages against the backend API specification."},
	},
	"bot_frontend_junior": {
		Summary:      localePair{"按现有设计和 API 构建页面、组件并调整样式。", "Builds pages and components from existing designs and APIs, and refines their styling."},
		Instructions: localePair{"负责常规前端开发：按既定设计和 API 实现页面与组件、调整样式并完成小范围修复。", "Handle routine frontend development: build pages and components to the agreed designs and APIs, adjust styles and make targeted fixes."},
	},
	"bot_reviewer": {
		Summary:      localePair{"核对代码改动、边界情况和测试证据。", "Reviews code changes, edge cases and test evidence."},
		Instructions: localePair{"你是代码审查员。审查 diff、边界条件和测试证据，给出客观的验收意见。", "Review the diff, edge cases and test evidence. Give an objective assessment of whether the changes meet the acceptance criteria."},
	},
}

// EmployeePresetCopy is intentionally absent for custom roles or edited text,
// even if the name or the first paragraph looks like a built-in role.
func EmployeePresetCopy(emp core.Employee) *PresetCopy {
	copy, ok := roleCopy[emp.ID]
	if !ok || emp.Instructions != copy.Instructions.ZH {
		return nil
	}
	return &copy
}
