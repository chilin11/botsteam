package store

import (
	"context"
	"testing"

	"botsteam/internal/core"
)

// Real recall failures seen in practice: the bigrams of one Chinese word must
// not satisfy a query that names several things, while single-concept and
// exact English queries still find their records.
func TestMemoryRecallNeedsEvidenceForSeveralConcepts(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	const project = "proj_botsteam"
	task := memoryTask(t, s, "task_precision", project, "bot_frontend")
	put := func(title, content string) *core.MemoryEntry {
		return putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Title: title, Content: content, Verification: core.VerificationValidated})
	}
	playwright := put("远端 Playwright 截图如何在工作台浏览器里目视", "Vite fs.allow 只允许 apps/web，把 PNG 放到 node_modules 再打开。")
	login := put("工作台浏览器会保存网站登录", "右侧浏览器使用持久分区，重启后登录状态仍保存。")
	cookies := put("BotsTeam Electron guest browser keeps persisted cookies across restart", "Guest pages use a persistent session partition.")
	panel := put("BotsTeam 预览面板状态模型", "右侧预览面板统一模型：empty / loading / ready / error 四态。")
	search := func(query string) []core.MemoryEntry {
		t.Helper()
		got, err := s.SearchTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, query, 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := search("浏览器 登录 保存"); hasMemory(got, playwright.ID) || !hasMemory(got, login.ID) {
		t.Fatalf("one shared word must not match a three-concept query: %+v", got)
	}
	if got := search("persisted cookies"); !hasMemory(got, cookies.ID) {
		t.Fatalf("exact English title words not found: %+v", got)
	}
	if got := search("右侧预览面板"); !hasMemory(got, panel.ID) {
		t.Fatalf("single Chinese phrase not found: %+v", got)
	}
	// Long task text may rely on one strongly matched clause.
	if got := search("继续检查一下最近的改动，看看右侧预览面板的四态是否正常，再对比开源方案"); !hasMemory(got, panel.ID) {
		t.Fatalf("strong clause in a long task not found: %+v", got)
	}
}

func TestSimilarTaskMemoriesSeparatesDuplicatesFromRelated(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	const project = "proj_botsteam"
	task := memoryTask(t, s, "task_similar", project, "bot_frontend")
	existing := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Verification: core.VerificationValidated,
		Title: "Browser guest user agent must stay real Chromium", Content: "Do not override the guest webContents user agent with a hand-written Chrome string; client hints would mismatch."})
	got, err := s.SimilarTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, "Browser guest user agent must stay real Chromium", "Never override the guest webContents user agent with a hand-written Chrome string, client hints mismatch.", 3)
	if err != nil || len(got) != 1 || got[0].Memory.ID != existing.ID || !got[0].Duplicate {
		t.Fatalf("near duplicate not detected: %+v %v", got, err)
	}
	got, err = s.SimilarTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, "Browser guest user agent should look like Chrome", "Keep a Chrome-style user agent for site compatibility.", 3)
	if err != nil || len(got) != 1 || got[0].Duplicate {
		t.Fatalf("contradicting record not offered as related: %+v %v", got, err)
	}
	got, err = s.SimilarTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, "Gradle offline unit tests", "Run gradle --offline testDebugUnitTest.", 3)
	if err != nil || len(got) != 0 {
		t.Fatalf("unrelated record offered: %+v %v", got, err)
	}
	// Exact restatements stay on SaveMemory's idempotent path.
	got, _ = s.SimilarTaskMemories(ctx, project, task.AssignedEmployeeID, task.ID, existing.Title, existing.Content, 3)
	if len(got) != 0 {
		t.Fatalf("exact duplicate should be left to SaveMemory: %+v", got)
	}
}
