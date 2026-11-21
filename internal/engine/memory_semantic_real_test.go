package engine

import (
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

// Opt-in quality gate. CI's deterministic encoder tests never use this service.
func TestMemorySemanticRealEncoder(t *testing.T) {
	addr := os.Getenv("BOTSTEAM_TEST_MEMORY_EMBEDDING_ADDR")
	if addr == "" {
		t.Skip("explicit offline local E5 service required")
	}
	sem, err := NewLoopbackMemorySemantic(addr, os.Getenv("BOTSTEAM_TEST_MEMORY_EMBEDDING_MODEL"), DefaultMemorySemanticFloor)
	if err != nil {
		t.Fatal(err)
	}
	e, s, task := memoryFixture(t)
	records := [][2]string{
		{"Gradle wrapper", "Build the debug Android APK with ./gradlew :app:assembleDebug. Prefer the repository wrapper to a global install."},
		{"编辑器鼠标连点后焦点丢失", "窗口拖拽区域抢占按键，给编辑控件设置 non-draggable。双击后焦点应保留在文本编辑控件。"},
		{"蓝绿发布回退", "服务切流后保留上一版实例；新版本健康检查失败时将流量切回仍在运行的旧节点。"},
		{"iOS archive signing", "Use xcodebuild archive and the existing Apple signing identity. It produces an iOS archive, not an Android package."},
		{"浏览器页面滚动", "将滚轮事件传给有内容溢出的容器，不从右侧编辑器截获导航按键。"},
		{"SQLite WAL snapshot", "Back up the database using the Online Backup API and compare the original table counts."},
		{"Provider 503 retry", "On temporary upstream errors use a bounded delay; terminal quota and auth errors do not retry."},
		{"Docker Compose 日志", "读取容器最近输出诊断 API 状态，不重启已运行的容器。"},
		{"Search cursor", "Keep paging state tied to the selected project and ignore responses from older searches."},
	}
	ids := make([]string, len(records))
	for i, pair := range records {
		ids[i] = addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: pair[0], Content: pair[1]}).ID
	}
	top3 := func(rows []recalledMemory, id string) bool {
		for _, r := range rows[:min(len(rows), 3)] {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	queries := [][]string{
		{"安卓怎么打包", "怎么从手机项目生成可安装的调试包", "没有系统构建工具也想编出测试版安装包", "怎样编译 Android 的调试发行件", "Android test build using the repo launcher", "生成安卓调试安装文件用哪个工程脚本"},
		{"双击输入框没反应", "编辑区域点两下之后键盘不再响应", "为什么窗口顶部改文字时光标突然没了", "double click text input steals keyboard focus", "文本框再点一次无法继续输入", "补救编辑区域被当成可拖动标题栏"},
		{"升级出错怎么恢复旧服务", "线上新程序不健康怎么切回之前的节点", "deployment failed; redirect requests to the old instance", "流量改到新版后遇到故障如何恢复", "新容器启动验证失败要还原以前的流量路径", "服务更新异常但保留了上一套实例，怎样恢复"},
	}
	var baseline, hybrid, restoredOriginal int
	var elapsed []time.Duration
	var cold time.Duration
	for group, qs := range queries {
		for i, query := range qs {
			e.opts.MemorySemantic = nil
			before := top3(searchFixtureMemory(t, e, task, query), ids[group])
			e.opts.MemorySemantic = sem
			started := time.Now()
			after := top3(searchFixtureMemory(t, e, task, query), ids[group])
			if group == 0 && i == 0 {
				cold = time.Since(started)
			} else {
				elapsed = append(elapsed, time.Since(started))
			}
			if before {
				baseline++
			}
			if after {
				hybrid++
			}
			if i == 0 && !before && after {
				restoredOriginal++
			}
		}
	}
	newDistractors := 0
	for _, q := range []string{"明天东京会下雨吗", "怎么养室内蕨类植物", "故障电源用万用表测哪个引脚", "吉他标准调弦是哪六个音", "怎样算按揭月供", "翻译成西班牙语有什么惯用说法", "怎样固定照片中人物的肤色", "查火车站换乘和票价", "隔夜面团适合什么温度发酵", "Raspberry Pi 上旋转屏幕方向"} {
		for _, r := range searchFixtureMemory(t, e, task, q) {
			if r.Retrieval.Method == "semantic" {
				newDistractors++
				break
			}
		}
	}
	for _, exact := range []string{"Gradle wrapper", ":app:assembleDebug", "蓝绿发布回退"} {
		e.opts.MemorySemantic = nil
		before := searchFixtureMemory(t, e, task, exact)
		e.opts.MemorySemantic = sem
		after := searchFixtureMemory(t, e, task, exact)
		if len(before) == 0 || len(after) == 0 || before[0].ID != after[0].ID || after[0].Retrieval.Method != "keyword" {
			t.Errorf("exact result changed for %q", exact)
		}
	}
	sort.Slice(elapsed, func(i, j int) bool { return elapsed[i] < elapsed[j] })
	p95 := elapsed[(95*len(elapsed)+99)/100-1]
	t.Logf("local model %s: Top3 %d/18 -> %d/18; restored original %d/3; unrelated semantic %d/10; cold=%s warm-p95=%s", strings.TrimSpace(os.Getenv("BOTSTEAM_TEST_MEMORY_EMBEDDING_MODEL")), baseline, hybrid, restoredOriginal, newDistractors, cold.Round(time.Millisecond), p95.Round(time.Millisecond))
	if restoredOriginal < 2 || hybrid <= baseline || newDistractors > 1 || p95 >= time.Second {
		t.Error("offline semantic quality gate did not pass; keep experimental and disabled by default")
	}
}
