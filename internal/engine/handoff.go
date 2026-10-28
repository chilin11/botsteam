package engine

import (
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

// FormatHandoffContext formats an upstream handoff contract into a structured context block for downstream bots.
func FormatHandoffContext(h *core.HandoffContract) string {
	if h == nil {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("\n\n---\n### [上游任务交付契约 (来自前序任务)]\n")
	sb.WriteString(fmt.Sprintf("- **交付摘要**: %s\n", h.Summary))
	if h.CommitSHA != "" {
		sb.WriteString(fmt.Sprintf("- **关联代码版本 (Commit SHA)**: %s\n", h.CommitSHA))
	}
	if len(h.ChangedFiles) > 0 {
		sb.WriteString(fmt.Sprintf("- **已修改/新增文件**: %s\n", strings.Join(h.ChangedFiles, ", ")))
	}
	if h.APISpec != "" {
		sb.WriteString("- **API 端点与数据结构契约**:\n```\n")
		sb.WriteString(h.APISpec)
		sb.WriteString("\n```\n")
	}
	if h.TestEvidence != "" {
		sb.WriteString(fmt.Sprintf("- **自动化测试与验收证据**: %s\n", h.TestEvidence))
	}
	if h.UnresolvedIssues != "" {
		sb.WriteString(fmt.Sprintf("- **注意/未解决事项**: %s\n", h.UnresolvedIssues))
	}
	sb.WriteString("---\n\n")
	return sb.String()
}

// BuildHandoff extracts or builds a versioned HandoffContract from a completed task's summary.
func BuildHandoff(taskID, employeeID, commitSHA, summary, apiSpec string, changedFiles []string, testEvidence, unresolved string, revision int) *core.HandoffContract {
	if revision <= 0 {
		revision = 1
	}
	return &core.HandoffContract{
		SourceTaskID:     taskID,
		SourceEmployeeID: employeeID,
		CommitSHA:        commitSHA,
		Summary:          summary,
		APISpec:          apiSpec,
		ChangedFiles:     changedFiles,
		TestEvidence:     testEvidence,
		UnresolvedIssues: unresolved,
		Revision:         revision,
		CreatedAt:        time.Now().UTC(),
	}
}
