package com.chi.botsteam.android;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Before;
import org.junit.Test;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

public class DispatchDiagramTest {
    private static final DispatchDiagram.Size SIZE = new DispatchDiagram.Size(1, 150, 84, 100, 20);
    private final Map<String, JSONObject> tasks = new LinkedHashMap<>();
    private final List<JSONObject> plans = new ArrayList<>();
    private JSONObject root;

    @Before public void turn() throws Exception { root = task("root", "running").put("title", "Turn"); root.remove("parent_id"); }

    /** A member of the round: its Bot has the same ID, handed out by the coordinator. */
    private JSONObject task(String id, String status, String... needs) throws Exception {
        JSONObject task = new JSONObject().put("id", id).put("title", "Do " + id).put("assigned_employee_id", id).put("parent_id", "root").put("status", status)
                .put("project_id", "p").put("conversation_id", "c").put("channel", "project").put("created_at", String.format("2026-01-01T00:%02d:00Z", tasks.size()));
        if (needs.length > 0) task.put("dependency_task_ids", new JSONArray(Arrays.asList(needs)));
        tasks.put(id, task); return task;
    }
    private JSONObject review(String id, String status, String... needs) throws Exception { return task(id, status, needs).put("kind", "review"); }
    /** One saved dispatch; each item is "key" or "key<dependency,dependency", with the key as task ID. */
    private void plan(String... items) throws Exception {
        JSONArray works = new JSONArray();
        for (String item : items) {
            String[] parts = item.split("<"); JSONObject task = tasks.get(parts[0]);
            JSONObject work = new JSONObject().put("key", parts[0]).put("assigned_employee_id", parts[0]);
            if (task != null) work.put("task_id", parts[0]).put("kind", task.optString("kind"));
            if (parts.length > 1) work.put("depends_on", new JSONArray(Arrays.asList(parts[1].split(","))));
            works.put(work);
        }
        plans.add(new JSONObject().put("tasks", works));
    }
    private List<DispatchDiagram> batches(boolean zh) {
        List<JSONObject> members = new ArrayList<>(tasks.values()); members.remove(root);
        return DispatchDiagram.batches(root, plans, members, tasks, id -> id.toUpperCase(java.util.Locale.ROOT), zh);
    }
    private DispatchDiagram only() { List<DispatchDiagram> all = batches(true); assertEquals(1, all.size()); return all.get(0); }
    private static String columns(DispatchDiagram diagram) {
        StringBuilder out = new StringBuilder(); int column = 0;
        for (DispatchDiagram.Node node : diagram.nodes) { out.append(out.length() == 0 ? "" : node.column == column ? "," : " | ").append(node.id); column = node.column; }
        return out.toString();
    }
    private static String edges(DispatchDiagram diagram) {
        List<String> out = new ArrayList<>(); for (DispatchDiagram.Edge edge : diagram.edges) out.add(edge.from + ">" + edge.to + ":" + edge.kind.name().toLowerCase(java.util.Locale.ROOT));
        return String.join(" ", out);
    }
    private static DispatchDiagram.Edge edge(DispatchDiagram diagram, String from, String to) {
        for (DispatchDiagram.Edge edge : diagram.edges) if (edge.from.equals(from) && edge.to.equals(to)) return edge;
        throw new AssertionError(from + ">" + to);
    }

    @Test public void aRoundWithoutMembersHasNoDiagram() {
        assertTrue(batches(true).isEmpty());
    }

    @Test public void focusAndIssueNavigationUseTheSameMembersAsTheAttentionCount() throws Exception {
        task("worker", "running"); task("failure", "failed"); task("question", "running").put("phase", "waiting_question");
        plan("worker", "failure", "question");
        DispatchDiagram graph = only();
        assertEquals(2, graph.attention); assertEquals(2, graph.issues.size());
        assertEquals("failure", graph.focus().id); assertEquals("question", graph.issues.get(1).id);
        tasks.get("failure").put("status", "completed"); tasks.get("question").put("status", "completed");
        assertEquals("worker", only().focus().id);
        tasks.get("worker").put("status", "completed"); assertNull(only().focus());
    }

    @Test public void parallelMembersShareTheExecuteColumnAndTheReviewGateClosesIt() throws Exception {
        task("api", "running"); task("page", "completed"); review("gate", "pending", "api", "page");
        plan("api", "page", "gate<api,page"); DispatchDiagram diagram = only();
        assertEquals("root | api,page | gate", columns(diagram)); assertEquals(Arrays.asList("调度", "执行", "审查"), diagram.lanes);
        assertEquals(Arrays.asList("COORDINATE", "EXECUTE", "REVIEW"), batches(false).get(0).lanes);
        assertEquals("root>api:delegation root>page:delegation api>gate:dependency page>gate:dependency", edges(diagram));
        assertEquals("等待 API", diagram.node("gate").status.label); assertEquals("审查", diagram.node("gate").badge(true));
        assertEquals(3, diagram.total); assertEquals(1, diagram.running); assertEquals(1, diagram.settled); assertEquals(0, diagram.attention);
        assertEquals("API", diagram.node("api").name); assertEquals("Do api", diagram.node("api").title); assertTrue(diagram.node("root").coordinator);
    }

    @Test public void aChainAddsOneFollowOnColumnPerDependency() throws Exception {
        task("a", "completed"); task("b", "running", "a"); task("c", "pending"); review("gate", "pending");
        plan("a", "b<a", "c<b", "gate<c"); DispatchDiagram diagram = only();
        assertEquals("root | a | b | c | gate", columns(diagram)); assertEquals(Arrays.asList("调度", "执行", "依赖执行", "依赖执行", "审查"), diagram.lanes);
        assertEquals("root>a:delegation a>b:dependency b>c:dependency c>gate:dependency", edges(diagram));
    }

    @Test public void aReviewOfAnEarlyBranchStillStandsLast() throws Exception {
        task("a", "completed"); task("b", "running", "a"); task("c", "pending", "b"); task("free", "running"); review("gate", "pending", "free"); review("second", "pending", "gate");
        plan("a", "b", "c", "free", "gate", "second"); DispatchDiagram diagram = only();
        assertEquals("root | a,free | b | c | gate | second", columns(diagram)); assertEquals("审查", diagram.lanes.get(4)); assertEquals("审查", diagram.lanes.get(5));
    }

    @Test public void aFixAfterAReviewInTheSameDispatchIsRework() throws Exception {
        task("a", "completed"); review("gate", "completed", "a").put("result_summary", "CHANGES_REQUESTED\nFix the timeout."); task("fix", "running", "gate");
        plan("a", "gate", "fix"); DispatchDiagram diagram = only();
        assertEquals("root | a | gate | fix", columns(diagram)); assertEquals(DispatchDiagram.Kind.REWORK, edge(diagram, "gate", "fix").kind);
        assertEquals(DispatchDiagram.Route.ACTIVE, edge(diagram, "gate", "fix").signal.route); assertEquals("按审查意见修复中", edge(diagram, "gate", "fix").signal.label);
        assertEquals(1, diagram.attention);
    }

    @Test public void aLaterDispatchKeepsItsRealSourcesAsReferences() throws Exception {
        task("author", "completed"); review("review", "completed", "author").put("result_summary", "CHANGES_REQUESTED\nFix it."); plan("author", "review<author");
        task("fix", "running", "author", "review"); plan("fix");
        List<DispatchDiagram> all = batches(true); assertEquals(2, all.size()); assertEquals(1, all.get(0).number); DispatchDiagram diagram = all.get(1);
        assertEquals(2, diagram.number); assertEquals("author,review | fix", columns(diagram)); assertEquals(Arrays.asList("前序任务", "执行"), diagram.lanes);
        assertEquals("author>fix:dependency review>fix:rework", edges(diagram));
        assertTrue(diagram.node("review").reference); assertEquals("前序审查", diagram.node("review").badge(true)); assertEquals("Prior task", diagram.node("author").badge(false));
        assertEquals(DispatchDiagram.State.CHANGES, diagram.node("review").status.state);
        assertEquals("prior findings are not a problem of this dispatch", 0, diagram.attention); assertEquals(1, diagram.total); assertEquals(1, diagram.running);
        assertEquals("fix", diagram.focus().id); assertTrue(diagram.issues.isEmpty());
        assertNull("no invented link to the coordinator", diagram.node("root"));
    }

    @Test public void referencesAreDirectAndFromTheSameConversationOnly() throws Exception {
        task("ancestor", "completed"); task("prior", "completed", "ancestor"); task("other", "completed").put("project_id", "elsewhere"); task("nested", "completed").put("parent_id", "prior");
        plan("ancestor", "prior", "other", "nested");
        task("fix", "pending", "prior", "other", "nested", "missing"); task("fresh", "pending"); task("lost", "pending", "missing"); plan("fix", "fresh", "lost");
        DispatchDiagram diagram = batches(true).get(1);
        assertEquals("root | prior | fix,fresh,lost", columns(diagram)); assertEquals(Arrays.asList("调度", "前序任务", "执行"), diagram.lanes);
        assertEquals("an unresolved dependency is not rewritten as a delegation", "prior>fix:dependency root>fresh:delegation", edges(diagram));
    }

    @Test public void onlySavedTasksAreDrawn() throws Exception {
        task("a", "completed"); task("orphan", "completed").put("parent_id", "unknown"); plan("a", "orphan", "unissued", "a");
        DispatchDiagram diagram = only();
        assertEquals("root | a,orphan", columns(diagram)); assertEquals("root>a:delegation", edges(diagram)); assertEquals(2, diagram.total);
        tasks.remove("a"); tasks.remove("orphan"); assertTrue(batches(true).isEmpty());
    }

    @Test public void aTaskWaitingForAnUnissuedPlanEntryIsNotADelegation() throws Exception {
        task("b", "pending"); plan("later", "b<later"); DispatchDiagram diagram = only();
        assertEquals("", edges(diagram)); assertEquals("等待 LATER", diagram.node("b").status.label);
    }

    @Test public void unplannedMembersJoinTheDispatchBeforeThem() throws Exception {
        task("a", "completed"); task("early", "completed"); task("b", "running"); task("late", "pending", "b"); task("child", "running").put("parent_id", "late");
        plan("a"); plan("b"); List<DispatchDiagram> all = batches(true);
        assertEquals("root | a,early", columns(all.get(0))); assertEquals("root | b | late | child", columns(all.get(1)));
        assertEquals("root>b:delegation b>late:dependency late>child:delegation", edges(all.get(1))); assertEquals("等待 B", all.get(1).node("late").status.label);
        plans.clear(); DispatchDiagram legacy = only();
        assertEquals(0, legacy.number); assertEquals(5, legacy.total);
    }

    @Test public void cyclesNeitherLoopNorLeaveTheCanvas() throws Exception {
        task("a", "pending", "b"); task("b", "pending", "a", "b"); task("c", "pending", "b"); plan("a<b", "b<a", "c<b");
        DispatchDiagram diagram = only(); assertEquals(4, diagram.nodes.size()); assertEquals("a>b:dependency b>a:dependency b>c:dependency", edges(diagram));
        fits(diagram); assertTrue(diagram.lanes.size() <= 4);
    }

    private DispatchDiagram.Status status(String status, String phase, String summary, String kind) throws Exception {
        JSONObject task = new JSONObject().put("status", status).put("phase", phase).put("result_summary", summary).put("kind", kind);
        return DispatchDiagram.status(new TeamStages.Work("k", "t", "b", "", kind, null), task, Collections.emptyMap(), tasks, id -> id, true);
    }
    private void state(DispatchDiagram.State state, String label, String status, String phase, String summary, String kind) throws Exception {
        DispatchDiagram.Status actual = status(status, phase, summary, kind); assertEquals(label, state, actual.state); assertEquals(label, actual.label);
    }
    @Test public void nodeStatesFollowTheSavedTask() throws Exception {
        state(DispatchDiagram.State.QUEUED, "排队中", "pending", "", "", ""); state(DispatchDiagram.State.QUEUED, "排队 · 工作区被其他对话占用", "pending", "workspace_queue", "", "");
        state(DispatchDiagram.State.QUEUED, "排队 · 等待空闲执行位", "pending", "run_slot_queue", "", "");
        state(DispatchDiagram.State.RUNNING, "执行中", "running", "", "", ""); state(DispatchDiagram.State.RUNNING, "启动中", "running", "starting", "", "");
        state(DispatchDiagram.State.RUNNING, "压缩上下文中", "running", "compacting", "", ""); state(DispatchDiagram.State.RUNNING, "保存附件中", "running", "saving_attachments", "", "");
        state(DispatchDiagram.State.APPROVAL, "等待你的授权", "running", "waiting_approval", "", ""); state(DispatchDiagram.State.APPROVAL, "等待你的选择", "running", "waiting_input", "", "");
        state(DispatchDiagram.State.WAITING, "等待额度重置", "running", "waiting_quota_reset", "", ""); state(DispatchDiagram.State.WAITING, "等待远端清理", "running", "waiting_cleanup", "", "");
        state(DispatchDiagram.State.BLOCKED, "已中断 · 清理待核验", "interrupted", "cleanup_unknown", "", "");
        state(DispatchDiagram.State.DONE, "已完成", "completed", "", "APPROVE", ""); state(DispatchDiagram.State.DONE, "已完成", "completed", "", "Looks fine", "review");
        state(DispatchDiagram.State.APPROVED, "审查通过", "completed", "", "**APPROVE**\nCHANGES_REQUESTED earlier", "review");
        for (String text : Arrays.asList("NOT APPROVED", "Cannot APPROVE", "DISAPPROVE", "No CHANGES_REQUESTED", "APPROVE / CHANGES_REQUESTED", "Notes\nAPPROVE"))
            state(DispatchDiagram.State.DONE, "已完成", "completed", "", text, "review");
        state(DispatchDiagram.State.CHANGES, "需要修改", "completed", "", "changes_requested\nFix it", "review");
        state(DispatchDiagram.State.SKIPPED, "无改动 · 已跳过", "completed", "", "[Review skipped] nothing", "review");
        state(DispatchDiagram.State.CHANGES, "能力瓶颈 · 待升级", "failed", "", "ESCALATION_REQUIRED: ordering", "");
        state(DispatchDiagram.State.BLOCKED, "未执行 · 上游失败", "failed", "", "Not executed: dependency failed", ""); state(DispatchDiagram.State.FAILED, "失败", "failed", "", "boom", "");
        state(DispatchDiagram.State.STOPPED, "已停止", "cancelled", "", "", ""); state(DispatchDiagram.State.STOPPED, "已停止", "interrupted", "", "", "");
        assertEquals("排队中", DispatchDiagram.status(new TeamStages.Work("k", "", "", "", "", null), null, Collections.emptyMap(), tasks, id -> id, true).label);
    }
    @Test public void userControlOutranksThePhase() throws Exception {
        JSONObject stopping = task("a", "running").put("phase", "waiting_approval").put("control", new JSONObject().put("user_interrupted", true));
        task("b", "interrupted").put("control", new JSONObject().put("user_interrupted", true)); task("c", "failed").put("control", new JSONObject().put("user_interrupted", false).put("blocked_by", "b"));
        plan("a", "b", "c<b"); DispatchDiagram diagram = only();
        assertEquals(DispatchDiagram.State.STOPPING, diagram.node("a").status.state); assertEquals(DispatchDiagram.State.STOPPED, diagram.node("b").status.state);
        assertEquals("未执行 · 上游被打断", diagram.node("c").status.label); assertEquals(DispatchDiagram.Route.IDLE, edge(diagram, "root", "a").signal.route);
        stopping.remove("control"); assertEquals(DispatchDiagram.State.APPROVAL, only().node("a").status.state);
    }

    @Test public void theCoordinatorGoesQuietOnceItsDispatchEnded() throws Exception {
        root.put("phase", "waiting_children"); task("a", "running"); plan("a");
        assertEquals("等待成员", only().node("root").status.label); assertEquals(DispatchDiagram.State.RUNNING, only().node("root").status.state);
        assertEquals("a delegation follows the member, not the coordinator", DispatchDiagram.Route.ACTIVE, edge(only(), "root", "a").signal.route);
        tasks.get("a").put("status", "completed"); assertEquals("本批已结束", only().node("root").status.label); assertEquals(DispatchDiagram.State.DONE, only().node("root").status.state);
        plan("missing"); plans.remove(0); plans.get(0).getJSONArray("tasks").getJSONObject(0).put("task_id", "missing"); plans.get(0).getJSONArray("tasks").put(new JSONObject().put("key", "a").put("task_id", "a"));
        assertEquals("a task that was not read yet cannot end the dispatch", "等待成员", only().node("root").status.label);
    }

    private static DispatchDiagram.Route route(DispatchDiagram.Kind kind, DispatchDiagram.State from, DispatchDiagram.State to) {
        return DispatchDiagram.signal(kind, new DispatchDiagram.Status(from, "from"), new DispatchDiagram.Status(to, "to"), false).route;
    }
    @Test public void linksShowTheActivityOfTheirTarget() {
        DispatchDiagram.Kind delegation = DispatchDiagram.Kind.DELEGATION, dependency = DispatchDiagram.Kind.DEPENDENCY;
        assertEquals(DispatchDiagram.Route.IDLE, route(delegation, DispatchDiagram.State.RUNNING, DispatchDiagram.State.QUEUED));
        assertEquals(DispatchDiagram.Route.ACTIVE, route(delegation, DispatchDiagram.State.QUEUED, DispatchDiagram.State.RUNNING));
        assertEquals(DispatchDiagram.Route.ACTIVE, route(dependency, DispatchDiagram.State.RUNNING, DispatchDiagram.State.WAITING));
        assertEquals(DispatchDiagram.Route.ACTIVE, route(dependency, DispatchDiagram.State.DONE, DispatchDiagram.State.RUNNING));
        assertEquals(DispatchDiagram.Route.IDLE, route(dependency, DispatchDiagram.State.DONE, DispatchDiagram.State.WAITING));
        for (DispatchDiagram.State ended : new DispatchDiagram.State[]{DispatchDiagram.State.DONE, DispatchDiagram.State.APPROVED, DispatchDiagram.State.SKIPPED, DispatchDiagram.State.STOPPED, DispatchDiagram.State.STOPPING})
            assertEquals(DispatchDiagram.Route.IDLE, route(dependency, DispatchDiagram.State.FAILED, ended));
        for (DispatchDiagram.State waiting : new DispatchDiagram.State[]{DispatchDiagram.State.APPROVAL, DispatchDiagram.State.BLOCKED, DispatchDiagram.State.CHANGES})
            assertEquals(DispatchDiagram.Route.ATTENTION, route(delegation, DispatchDiagram.State.RUNNING, waiting));
        assertEquals(DispatchDiagram.Route.FAILED, route(dependency, DispatchDiagram.State.FAILED, DispatchDiagram.State.WAITING));
        assertEquals(DispatchDiagram.Route.FAILED, route(dependency, DispatchDiagram.State.DONE, DispatchDiagram.State.FAILED));
        for (DispatchDiagram.State source : new DispatchDiagram.State[]{DispatchDiagram.State.STOPPED, DispatchDiagram.State.STOPPING, DispatchDiagram.State.BLOCKED, DispatchDiagram.State.CHANGES, DispatchDiagram.State.APPROVAL})
            assertEquals(DispatchDiagram.Route.ATTENTION, route(dependency, source, DispatchDiagram.State.WAITING));
        assertEquals(DispatchDiagram.Route.ACTIVE, route(DispatchDiagram.Kind.REWORK, DispatchDiagram.State.CHANGES, DispatchDiagram.State.RUNNING));
    }

    /** Everything stays on the canvas, cards never overlap and no link runs through a card. */
    private static DispatchDiagram.Layout fits(DispatchDiagram diagram) {
        DispatchDiagram.Layout layout = diagram.layout(SIZE); List<DispatchDiagram.Box> boxes = new ArrayList<>(layout.boxes.values());
        assertEquals(diagram.nodes.size(), boxes.size()); assertEquals(diagram.edges.size(), layout.lines.size());
        for (DispatchDiagram.Box box : boxes) {
            assertTrue(box.x >= SIZE.pad && box.y >= SIZE.pad + SIZE.heading && box.right() <= layout.width - SIZE.pad && box.bottom() <= layout.height - SIZE.pad);
            for (DispatchDiagram.Box other : boxes) assertTrue(box == other || box.right() <= other.x || other.right() <= box.x || box.bottom() <= other.y || other.bottom() <= box.y);
        }
        for (DispatchDiagram.Line line : layout.lines) {
            float[] p = line.points; DispatchDiagram.Box from = layout.boxes.get(line.edge.from), to = layout.boxes.get(line.edge.to);
            assertEquals(from.right(), p[0], .01f); assertEquals(from.middle(), p[1], .01f); assertEquals(to.x, p[p.length - 2], .01f);
            assertTrue(p[p.length - 1] > to.y && p[p.length - 1] < to.bottom());
            for (int i = 0; i < p.length; i += 2) assertTrue(p[i] >= 0 && p[i] <= layout.width && p[i + 1] >= 0 && p[i + 1] <= layout.height);
            if (!line.curve) for (int i = 0; i + 3 < p.length; i += 2) for (DispatchDiagram.Box box : boxes)
                assertFalse(line.edge.from + ">" + line.edge.to, Math.max(p[i], p[i + 2]) > box.x + .5f && Math.min(p[i], p[i + 2]) < box.right() - .5f && Math.max(p[i + 1], p[i + 3]) > box.y && Math.min(p[i + 1], p[i + 3]) < box.bottom());
        }
        return layout;
    }
    @Test public void longLinksGoAroundCardsAndLiveUpdatesDoNotMoveAnything() throws Exception {
        task("a", "running"); task("b", "pending"); task("c", "pending"); task("d", "pending", "a"); task("e", "pending", "a", "b"); task("f", "pending", "b", "d"); task("solo", "pending", "f");
        review("gate", "pending", "a", "b", "c", "d", "e", "f", "solo"); plan("a", "b", "c", "d", "e", "f", "solo", "gate");
        DispatchDiagram.Layout before = fits(only()); assertTrue(before.lines.stream().anyMatch(line -> !line.curve));
        List<Float> ports = new ArrayList<>(); for (DispatchDiagram.Line line : before.lines) if (line.edge.to.equals("gate")) ports.add(line.points[line.points.length - 1]);
        assertEquals("each link has its own arrow", 7, ports.stream().distinct().count());
        tasks.get("a").put("status", "completed"); tasks.get("b").put("status", "failed"); DispatchDiagram.Layout after = fits(only());
        assertEquals(before.width, after.width, 0); assertEquals(before.height, after.height, 0);
        for (String id : before.boxes.keySet()) { assertEquals(before.boxes.get(id).x, after.boxes.get(id).x, 0); assertEquals(before.boxes.get(id).y, after.boxes.get(id).y, 0); }
    }
    @Test public void oneExecuteColumnFitsANarrowPhone() throws Exception {
        task("a", "running"); task("b", "running"); plan("a", "b"); assertTrue(fits(only()).width <= 296); // 360 dp minus sheet and card padding
    }
}
