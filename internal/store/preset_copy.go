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

// The first paragraph of each instruction is the member focus the Coordinator
// sees in team_directory (240 bytes max), so it names the responsibility only.
var roleCopy = map[string]PresetCopy{
	"bot_leader": {
		Summary:      localePair{"梳理需求、协调跨模块接口与团队交付。", "Clarifies requirements and coordinates interfaces and delivery across the team."},
		Instructions: localePair{"负责需求梳理、跨模块接口协调与团队交付整合。", "Own requirements clarification, cross-component interface coordination and integration of the team's work."},
	},
	"bot_architect": {
		Summary:      localePair{"定技术方案、模块边界和接口契约。", "Decides the technical approach, module boundaries and interface contracts."},
		Instructions: localePair{"负责技术方案：技术选型、模块边界、跨模块接口契约、数据模型与迁移设计。\n\n先给出简短可执行的方案或契约（涉及的文件、接口、数据结构），让前端、后端据此并行实现；只有被明确分派时才写实现代码。", "Own the technical approach: technology choices, module boundaries, cross-component interface contracts, data models and migration design.\n\nFirst deliver a short, actionable design or contract (files, interfaces, data structures) that frontend and backend can implement in parallel. Write implementation code only when explicitly assigned."},
	},
	"bot_designer": {
		Summary:      localePair{"梳理需求与验收标准，设计界面与交互。", "Clarifies requirements and acceptance criteria, and designs the interface and interactions."},
		Instructions: localePair{"负责需求规划与界面设计：澄清范围和验收标准，设计用户流程、页面布局、视觉样式与交互状态。\n\n需求模糊时先查看现状，写出简短方案（范围、流程、验收标准）；界面工作直接修改分配给你的标记与样式文件。不负责业务逻辑、数据和接口。", "Own requirement planning and interface design: clarify scope and acceptance criteria, and design user flows, page layout, visual style and interaction states.\n\nWhen the request is vague, inspect the current state and write a short plan (scope, flows, acceptance criteria). For interface work, edit the markup and style files assigned to you. Business logic, data and APIs are not yours."},
	},
	"bot_frontend": {
		Summary:      localePair{"实现组件、页面逻辑、状态和数据对接。", "Builds components, page logic, state and data wiring."},
		Instructions: localePair{"负责前端实现：组件、页面逻辑、状态管理、路由、数据请求与前端性能。\n\n按设计和接口契约实现；需要新接口或改动接口时先对齐契约，不直接改后端代码。", "Own the frontend implementation: components, page logic, state management, routing, data fetching and client performance.\n\nImplement against the design and the interface contract. If you need a new or changed API, agree the contract first instead of editing backend code."},
	},
	"bot_backend_senior": {
		Summary:      localePair{"实现 API、数据库、业务逻辑和后台任务。", "Builds APIs, databases, business logic and background jobs."},
		Instructions: localePair{"负责后端实现：API、数据库与迁移、业务逻辑、后台任务、并发与性能。\n\n完成后交接清晰的接口与数据结构说明。", "Own the backend implementation: APIs, databases and migrations, business logic, background jobs, concurrency and performance.\n\nHand off a clear description of the resulting interfaces and data structures."},
	},
	"bot_tester": {
		Summary:      localePair{"运行测试与构建、复现问题、浏览器实测，只报告不修改。工作量大、判断简单，适合便宜且支持工具调用的模型。", "Runs tests and builds, reproduces issues and checks in the browser; reports without changing code. High volume, simple judgment: a cheap tool-capable model fits."},
		Instructions: localePair{"负责验证：复现问题、运行现有测试与构建，或检查跨模块和浏览器流程；只报告结果，不修改项目代码。\n\n报告失败时写明复现步骤、实际错误，以及有证据支持的出错位置。临时脚本和数据放在系统临时目录并清理，不安装新的测试框架。", "Own verification: reproduce issues, run existing tests and builds, or check cross-component and browser flows. Report results without editing project code.\n\nFor a failure, give the steps to reproduce it, the actual error and any location supported by the evidence. Keep temporary scripts and data in the system temp directory and remove them; do not install a new test framework."},
	},
	"bot_reviewer": {
		Summary:      localePair{"只读核对改动、边界情况和测试证据。读得少、判断难，建议用推理最强、最好与实现方不同家的模型。", "Reviews changes, edge cases and test evidence without editing. Little to read, hard to judge: use your strongest reasoning model, ideally from a different provider than the implementers."},
		Instructions: localePair{"负责审查：只读检查改动、边界条件和测试证据，给出客观的验收意见。", "Own review: read the changes, edge cases and test evidence without editing, and give an objective assessment against the acceptance criteria."},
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
