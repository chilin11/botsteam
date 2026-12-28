package com.chi.botsteam.android;

import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.UnaryOperator;

/**
 * Port of web/pipeline.js diagram(): who one dispatch handed work to and what each task waits for.
 * Nodes are persisted tasks and edges their recorded dependencies or parents; nothing is inferred.
 */
final class DispatchDiagram {
    enum Kind { DELEGATION, DEPENDENCY, REWORK }
    enum Route { IDLE, ACTIVE, ATTENTION, FAILED }
    enum State {
        QUEUED, WAITING, RUNNING, APPROVAL, BLOCKED, CHANGES, APPROVED, SKIPPED, DONE, FAILED, STOPPED, STOPPING;
        boolean ok() { return this == DONE || this == APPROVED || this == SKIPPED; }
        boolean attention() { return this == APPROVAL || this == BLOCKED || this == CHANGES; }
        boolean needsReview() { return attention() || this == FAILED; }
    }
    static final class Status {
        final State state;
        final String label;
        Status(State state, String label) { this.state = state; this.label = label; }
    }
    static final class Signal {
        final Route route;
        final String label;
        Signal(Route route, String label) { this.route = route; this.label = label; }
    }
    static final class Node {
        final String id, employee, name, title;
        final Status status;
        final boolean coordinator, reference, review, readOnly;
        int column;
        private Node(String id, JSONObject task, TeamStages.Work work, Status status, boolean coordinator, boolean reference, UnaryOperator<String> nameOf) {
            this.id = id; this.status = status; this.coordinator = coordinator; this.reference = reference;
            employee = or(ChatState.string(task, "assigned_employee_id"), work.employee); name = nameOf.apply(employee);
            title = or(ChatState.string(task, "title"), work.title); review = or(ChatState.string(task, "kind"), work.kind).equals("review");
            readOnly = task.optBoolean("read_only");
        }
        String badge(boolean zh) {
            if (reference) return review ? (zh ? "前序审查" : "Prior review") : zh ? "前序任务" : "Prior task";
            return coordinator ? "" : review ? (zh ? "审查" : "Review") : readOnly ? (zh ? "只读" : "Read-only") : "";
        }
    }
    static final class Edge {
        final String from, to;
        final Kind kind;
        Signal signal;
        Edge(String from, String to, Kind kind) { this.from = from; this.to = to; this.kind = kind; }
    }

    /** 1-based dispatch number inside the round, as in the pipeline's "Batch N"; 0 without a saved plan. */
    final int number;
    final List<Node> nodes = new ArrayList<>();
    final List<Edge> edges = new ArrayList<>();
    final List<String> lanes = new ArrayList<>();
    final List<Node> issues = new ArrayList<>();
    /** The dispatch's own tasks; the coordinator and prior sources are not counted. */
    int total, running, attention, settled;
    private final Map<String, Node> byId = new HashMap<>();

    private DispatchDiagram(int number) { this.number = number; }

    /**
     * One diagram per dispatch of a round. Members no plan names join the dispatch that preceded them;
     * a round without members has none.
     */
    static List<DispatchDiagram> batches(JSONObject root, List<JSONObject> plans, List<JSONObject> members, Map<String, JSONObject> tasks, UnaryOperator<String> nameOf, boolean zh) {
        List<List<TeamStages.Work>> batches = new ArrayList<>(); Set<String> named = new HashSet<>();
        for (JSONObject plan : plans) {
            List<TeamStages.Work> works = TeamStages.works(plan.optJSONArray("tasks"));
            works.removeIf(work -> named.contains(work.taskId));
            for (TeamStages.Work work : works) if (!work.taskId.isEmpty()) named.add(work.taskId);
            batches.add(works);
        }
        if (batches.isEmpty()) batches.add(new ArrayList<>());
        List<List<TeamStages.Work>> extras = new ArrayList<>(); String[] started = new String[batches.size()];
        for (int i = 0; i < batches.size(); i++) {
            extras.add(new ArrayList<>()); started[i] = "";
            for (TeamStages.Work work : batches.get(i)) {
                String created = ChatState.string(tasks.get(work.taskId), "created_at");
                if (!created.isEmpty() && (started[i].isEmpty() || created.compareTo(started[i]) < 0)) started[i] = created;
            }
        }
        for (JSONObject member : members) {
            String id = ChatState.string(member, "id"), created = ChatState.string(member, "created_at"); if (!named.add(id)) continue;
            int owner = 0;
            for (int i = 1; i < started.length; i++) if (!started[i].isEmpty() && created.compareTo(started[i]) >= 0) owner = i;
            extras.get(owner).add(new TeamStages.Work(id, id, ChatState.string(member, "assigned_employee_id"), ChatState.string(member, "title"),
                    ChatState.string(member, "kind"), TeamStages.strings(member.optJSONArray("dependency_task_ids"))));
        }
        List<DispatchDiagram> out = new ArrayList<>();
        for (int i = 0; i < batches.size(); i++) {
            DispatchDiagram diagram = new DispatchDiagram(plans.isEmpty() ? 0 : i + 1);
            diagram.build(root, batches.get(i), extras.get(i), tasks, nameOf, zh);
            if (diagram.total > 0) out.add(diagram);
        }
        return out;
    }

    private void build(JSONObject root, List<TeamStages.Work> planned, List<TeamStages.Work> extra, Map<String, JSONObject> tasks, UnaryOperator<String> nameOf, boolean zh) {
        String rootId = ChatState.string(root, "id");
        Map<String, String> keys = new HashMap<>();
        for (TeamStages.Work work : planned) keys.put(work.key, work.taskId.isEmpty() ? "plan:" + work.key : work.taskId);
        Map<String, TeamStages.Work> plan = new HashMap<>(), all = new HashMap<>();
        for (TeamStages.Work work : planned) plan.put(work.key, work);
        for (JSONObject task : tasks.values()) all.put(ChatState.string(task, "id"), new TeamStages.Work("", ChatState.string(task, "id"), ChatState.string(task, "assigned_employee_id"), "", "", null));
        List<TeamStages.Work> works = new ArrayList<>();
        for (List<TeamStages.Work> column : TeamStages.stages(planned)) works.addAll(column);
        int own = works.size(); works.addAll(extra);

        List<Node> real = new ArrayList<>(); Map<String, Set<String>> declared = new HashMap<>(); boolean ended = true;
        for (int i = 0; i < works.size(); i++) {
            TeamStages.Work work = works.get(i); JSONObject task = tasks.get(work.taskId);
            if (work.taskId.isEmpty()) continue;
            if (task == null || !ChatState.terminal(ChatState.string(task, "status"))) ended = false;
            if (task == null || work.taskId.equals(rootId) || byId.containsKey(work.taskId)) continue;
            Node node = new Node(work.taskId, task, work, status(work, task, i < own ? plan : all, tasks, nameOf, zh), false, false, nameOf);
            real.add(node); byId.put(node.id, node);
            Set<String> needs = new LinkedHashSet<>(TeamStages.strings(task.optJSONArray("dependency_task_ids")));
            if (i < own) for (String key : work.dependsOn) if (keys.containsKey(key)) needs.add(keys.get(key));
            needs.remove(node.id);
            declared.put(node.id, needs);
        }
        if (real.isEmpty()) return;
        // A later dispatch keeps its direct earlier dependencies as reference nodes, never their ancestors.
        List<Node> references = new ArrayList<>();
        for (Node node : real) for (String id : declared.get(node.id)) {
            JSONObject source = tasks.get(id);
            if (byId.containsKey(id) || id.equals(rootId) || source == null || !ChatState.string(source, "parent_id").equals(rootId)
                    || !sameScope(source, root) || !sameScope(source, tasks.get(node.id))) continue;
            TeamStages.Work work = new TeamStages.Work(id, id, "", "", ChatState.string(source, "kind"), null);
            Node reference = new Node(id, source, work, status(work, source, Collections.emptyMap(), tasks, nameOf, zh), false, true, nameOf);
            references.add(reference); byId.put(id, reference);
        }
        for (Node node : real) {
            Set<String> needs = declared.get(node.id); String parent = ChatState.string(tasks.get(node.id), "parent_id");
            // An unresolved dependency stays unlinked; it is never rewritten as a delegation.
            for (String id : needs) {
                Node source = byId.get(id);
                if (source != null || id.equals(rootId)) edges.add(new Edge(id, node.id, source != null && source.review && source.status.state == State.CHANGES ? Kind.REWORK : Kind.DEPENDENCY));
            }
            if (needs.isEmpty() && !parent.isEmpty() && !parent.equals(node.id) && (byId.containsKey(parent) || parent.equals(rootId))) edges.add(new Edge(parent, node.id, Kind.DELEGATION));
        }

        Map<String, Integer> depths = new HashMap<>();
        for (Node node : real) depth(node.id, depths, new HashSet<>(), !references.isEmpty());
        for (Node node : references) depths.put(node.id, 0);
        gatesLast(real, depths);
        TreeMap<Integer, List<Node>> columns = new TreeMap<>();
        for (Node node : references) columns.computeIfAbsent(0, key -> new ArrayList<>()).add(node);
        for (Node node : real) columns.computeIfAbsent(depths.get(node.id), key -> new ArrayList<>()).add(node);
        List<List<Node>> groups = new ArrayList<>(columns.values());
        boolean hub = references.isEmpty(); for (Edge edge : edges) hub |= edge.from.equals(rootId);
        if (hub) {
            Status state = status(new TeamStages.Work("", rootId, "", "", "", null), root, Collections.emptyMap(), tasks, nameOf, zh);
            JSONObject control = root.optJSONObject("control");
            if (ended) state = new Status(State.DONE, zh ? "本批已结束" : "Batch ended");
            else if (ChatState.string(root, "phase").equals("waiting_children") && !ChatState.terminal(ChatState.string(root, "status")) && (control == null || !control.optBoolean("user_interrupted")))
                state = new Status(state.state, zh ? "等待成员" : "Waiting for team");
            Node node = new Node(rootId, root, new TeamStages.Work("", rootId, "", "", "", null), state, true, false, nameOf);
            byId.put(rootId, node); groups.add(0, Collections.singletonList(node));
        }
        int first = (hub ? 1 : 0) + (references.isEmpty() ? 0 : 1);
        for (int i = 0; i < groups.size(); i++) {
            boolean review = true, reference = true;
            for (Node node : groups.get(i)) { node.column = i; review &= node.review; reference &= node.reference; nodes.add(node); }
            lanes.add(hub && i == 0 ? (zh ? "调度" : "COORDINATE") : reference ? (zh ? "前序任务" : "PRIOR TASKS") : review ? (zh ? "审查" : "REVIEW")
                    : i == first ? (zh ? "执行" : "EXECUTE") : zh ? "依赖执行" : "FOLLOW-ON");
        }
        for (Edge edge : edges) edge.signal = signal(edge.kind, byId.get(edge.from).status, byId.get(edge.to).status, zh);
        total = real.size();
        for (Node node : real) {
            State state = node.status.state;
            if (state == State.RUNNING) running++;
            if (ChatState.terminal(ChatState.string(tasks.get(node.id), "status"))) settled++;
        }
        for (Node node : nodes) if (!node.coordinator && !node.reference && node.status.state.needsReview()) issues.add(node);
        attention = issues.size();
    }

    Node focus() {
        if (!issues.isEmpty()) return issues.get(0);
        for (Node node : nodes) if (!node.coordinator && !node.reference && node.status.state == State.RUNNING) return node;
        return null;
    }

    private int depth(String id, Map<String, Integer> depths, Set<String> path, boolean shifted) {
        Integer known = depths.get(id); if (known != null) return known;
        if (!path.add(id)) return 0; // malformed cycle: never loop
        int value = shifted && !byId.get(id).reference ? 1 : 0;
        for (Edge edge : edges) if (edge.to.equals(id) && byId.containsKey(edge.from)) value = Math.max(value, depth(edge.from, depths, path, shifted) + 1);
        path.remove(id); depths.put(id, value); return value;
    }
    /** A review nothing else builds on closes the dispatch, so it stands after all of its work. */
    private void gatesLast(List<Node> real, Map<String, Integer> depths) {
        int work = -1; List<Node> gates = new ArrayList<>();
        for (Node node : real) if (!node.review) work = Math.max(work, depths.get(node.id)); else if (!feedsWork(node.id, new HashSet<>())) gates.add(node);
        if (work < 0) return;
        gates.sort(Comparator.comparingInt(node -> depths.get(node.id)));
        for (Node gate : gates) {
            int value = Math.max(depths.get(gate.id), work + 1);
            for (Edge edge : edges) if (edge.to.equals(gate.id) && gates.indexOf(byId.get(edge.from)) >= 0 && gates.indexOf(byId.get(edge.from)) < gates.indexOf(gate))
                value = Math.max(value, depths.get(edge.from) + 1);
            depths.put(gate.id, value);
        }
    }
    private boolean feedsWork(String id, Set<String> seen) {
        if (!seen.add(id)) return false;
        for (Edge edge : edges) if (edge.from.equals(id) && (!byId.get(edge.to).review || feedsWork(edge.to, seen))) return true;
        return false;
    }
    private static boolean sameScope(JSONObject a, JSONObject b) {
        return ChatState.string(a, "project_id").equals(ChatState.string(b, "project_id")) && ChatState.string(a, "conversation_id").equals(ChatState.string(b, "conversation_id"))
                && ChatState.string(a, "channel").equals(ChatState.string(b, "channel"));
    }
    private static String or(String value, String fallback) { return value.isEmpty() ? fallback : value; }

    Node node(String id) { return byId.get(id); }

    /** web/pipeline.js nodeState(): only the task's saved status, phase, control and result decide. */
    static Status status(TeamStages.Work work, JSONObject task, Map<String, TeamStages.Work> plan, Map<String, JSONObject> tasks, UnaryOperator<String> nameOf, boolean zh) {
        if (task == null) return new Status(State.QUEUED, zh ? "排队中" : "Queued");
        String status = ChatState.string(task, "status"), phase = ChatState.string(task, "phase"), text = ChatState.string(task, "result_summary").trim();
        JSONObject control = task.optJSONObject("control");
        if (!ChatState.string(control, "blocked_by").isEmpty()) return new Status(State.BLOCKED, zh ? "未执行 · 上游被打断" : "Not run · upstream stopped");
        if (phase.equals("cleanup_unknown")) return new Status(State.BLOCKED, zh ? "已中断 · 清理待核验" : "Interrupted · cleanup unconfirmed");
        if (phase.equals("waiting_cleanup")) return new Status(State.WAITING, zh ? "等待远端清理" : "Waiting for remote cleanup");
        if (status.equals("completed")) {
            if (work.review() || ChatState.string(task, "kind").equals("review")) {
                if (text.startsWith("[Review skipped]")) return new Status(State.SKIPPED, zh ? "无改动 · 已跳过" : "No changes · skipped");
                String verdict = text.split("\n", 2)[0].trim().toUpperCase(java.util.Locale.ROOT);
                if (verdict.equals("CHANGES_REQUESTED") || verdict.equals("**CHANGES_REQUESTED**")) return new Status(State.CHANGES, zh ? "需要修改" : "Changes requested");
                if (verdict.equals("APPROVE") || verdict.equals("**APPROVE**")) return new Status(State.APPROVED, zh ? "审查通过" : "Approved");
            }
            return new Status(State.DONE, zh ? "已完成" : "Done");
        }
        if (status.equals("failed")) {
            if (text.startsWith("ESCALATION_REQUIRED:")) return new Status(State.CHANGES, zh ? "能力瓶颈 · 待升级" : "Capability blocker · needs escalation");
            return text.startsWith("Not executed") ? new Status(State.BLOCKED, zh ? "未执行 · 上游失败" : "Not run · upstream failed") : new Status(State.FAILED, zh ? "失败" : "Failed");
        }
        if (ChatState.terminal(status)) return new Status(State.STOPPED, zh ? "已停止" : "Stopped");
        if (control != null && control.optBoolean("user_interrupted")) return new Status(State.STOPPING, zh ? "停止中" : "Stopping");
        if (phase.equals("waiting_approval")) return new Status(State.APPROVAL, zh ? "等待你的授权" : "Awaiting approval");
        if (phase.equals("waiting_input") || phase.equals("waiting_question")) return new Status(State.APPROVAL, zh ? "等待你的选择" : "Waiting for your choice");
        if (status.equals("running")) switch (phase) {
            case "saving_attachments": return new Status(State.RUNNING, zh ? "保存附件中" : "Saving attachments");
            case "compacting": return new Status(State.RUNNING, zh ? "压缩上下文中" : "Compacting context");
            case ChatState.QUOTA_PHASE: return new Status(State.WAITING, zh ? "等待额度重置" : "Waiting for quota reset");
            case "starting": return new Status(State.RUNNING, zh ? "启动中" : "Starting");
            default: return new Status(State.RUNNING, zh ? "执行中" : "Working");
        }
        List<String> waiting = new ArrayList<>();
        for (String key : work.dependsOn) {
            TeamStages.Work dependency = plan.get(key);
            JSONObject source = dependency == null ? null : tasks.get(dependency.taskId);
            if (dependency != null && !ChatState.string(source, "status").equals("completed")) waiting.add(nameOf.apply(or(dependency.employee, ChatState.string(source, "assigned_employee_id"))));
        }
        if (!waiting.isEmpty()) return new Status(State.WAITING, (zh ? "等待 " : "Waiting for ") + String.join(" · ", waiting));
        if (phase.equals("workspace_queue")) return new Status(State.QUEUED, zh ? "排队 · 工作区被其他对话占用" : "Queued · workspace busy");
        if (phase.equals("run_slot_queue")) return new Status(State.QUEUED, zh ? "排队 · 等待空闲执行位" : "Queued · waiting for a run slot");
        return new Status(State.QUEUED, zh ? "排队中" : "Queued");
    }

    /** web/pipeline.js routeState(): a line shows its target's activity, never data transfer or progress. */
    static Signal signal(Kind kind, Status from, Status to, boolean zh) {
        State state = to.state, source = from.state;
        if (state.ok() || state == State.STOPPED) return new Signal(Route.IDLE, zh ? "任务已结束" : "Task ended");
        if (state == State.STOPPING) return new Signal(Route.IDLE, to.label);
        if (state == State.FAILED) return new Signal(Route.FAILED, zh ? "任务失败" : "Task failed");
        if (state.attention()) return new Signal(Route.ATTENTION, to.label);
        if (kind == Kind.DEPENDENCY) {
            if (source == State.FAILED) return new Signal(Route.FAILED, zh ? "上游失败" : "Upstream failed");
            if (source == State.BLOCKED || source == State.CHANGES || source == State.STOPPED || source == State.STOPPING) return new Signal(Route.ATTENTION, zh ? "上游需要处理" : "Upstream needs attention");
        }
        if (state == State.RUNNING) return new Signal(Route.ACTIVE, kind == Kind.REWORK ? (zh ? "按审查意见修复中" : "Fixing review findings") : zh ? "当前任务执行中" : "Task is working");
        if (kind == Kind.DEPENDENCY) { // the target is waiting or queued
            if (source == State.APPROVAL) return new Signal(Route.ATTENTION, zh ? "上游等待你的处理" : "Upstream awaits your input");
            if (source == State.RUNNING) return new Signal(Route.ACTIVE, zh ? "上游执行中，下游尚未启动" : "Upstream is working; downstream has not started");
        }
        return new Signal(Route.IDLE, to.label);
    }

    /** Pixel sizes measured by the view; unit is one dp. */
    static final class Size {
        final float unit, width, hub, height, heading, gapX, gapY, pad;
        Size(float unit, float width, float hub, float height, float heading) {
            this.unit = unit; this.width = width; this.hub = hub; this.height = height; this.heading = heading;
            gapX = 28 * unit; gapY = 14 * unit; pad = 12 * unit;
        }
    }
    static final class Box {
        final float x, y, w, h;
        final int column;
        Box(float x, float y, float w, float h, int column) { this.x = x; this.y = y; this.w = w; this.h = h; this.column = column; }
        float right() { return x + w; }
        float bottom() { return y + h; }
        float middle() { return y + h / 2; }
    }
    /** Neighbouring columns are joined by one smooth curve {from x,y, to x,y}; everything else by a right-angled line. */
    static final class Line {
        final Edge edge;
        final boolean curve;
        final float[] points;
        Line(Edge edge, boolean curve, float... points) { this.edge = edge; this.curve = curve; this.points = points; }
    }
    static final class Layout {
        final Map<String, Box> boxes = new LinkedHashMap<>();
        /** Left edge and width of each lane heading. */
        final List<float[]> lanes = new ArrayList<>();
        final List<Line> lines = new ArrayList<>();
        float width, height;
    }

    /** Columns left to right. Status never changes geometry, so a live diagram does not move. */
    Layout layout(Size size) {
        Layout out = new Layout(); int rows = 1; int[] count = new int[lanes.size()], row = new int[lanes.size()];
        for (Node node : nodes) rows = Math.max(rows, ++count[node.column]);
        float x = size.pad, top = size.pad + size.heading, step = size.height + size.gapY;
        for (int i = 0; i < count.length; i++) {
            float w = i == 0 && nodes.get(0).coordinator ? size.hub : size.width;
            out.lanes.add(new float[]{x, w}); x += w + size.gapX;
        }
        for (Node node : nodes) {
            float[] lane = out.lanes.get(node.column);
            out.boxes.put(node.id, new Box(lane[0], top + row[node.column]++ * step + (rows - count[node.column]) * step / 2, lane[1], size.height, node.column));
        }
        out.width = x - size.gapX + size.pad;
        float floor = top + rows * step - size.gapY;
        out.height = Math.max(floor, route(out, size, top, floor)) + size.pad;
        return out;
    }

    /** Returns the lowest line. Longer links use a clear gap between cards, else a channel below all of them. */
    private float route(Layout out, Size size, float top, float floor) {
        float unit = size.unit, lowest = floor; List<float[]> used = new ArrayList<>();
        int[] exits = new int[lanes.size()], enters = new int[lanes.size()];
        Map<Edge, Float> ports = ports(out, unit);
        List<Edge> ordered = new ArrayList<>(edges); // short links first, so longer ones wrap around them
        ordered.sort(Comparator.comparingInt(edge -> Math.abs(out.boxes.get(edge.to).column - out.boxes.get(edge.from).column)));
        for (Edge edge : ordered) {
            Box from = out.boxes.get(edge.from), to = out.boxes.get(edge.to);
            float sx = from.right(), sy = from.middle(), tx = to.x, ty = ports.get(edge);
            if (to.column == from.column + 1) { out.lines.add(new Line(edge, true, sx, sy, tx, ty)); continue; }
            float left = Math.min(sx, tx), right = Math.max(sx, tx), y = to.column > from.column ? corridor(out, size, from, to, ty, top, floor, used) : -1;
            for (int track = 0; y < 0; track++) { float below = floor + (10 + track * 7) * unit; if (free(used, below, left, right, 4 * unit)) y = below; }
            used.add(new float[]{y, left, right}); lowest = Math.max(lowest, y);
            float exit = Math.min(out.width - 3 * unit, sx + (8 + exits[from.column]++ % 3 * 3) * unit), enter = tx - (12 + enters[to.column]++ % 3 * 3) * unit;
            List<Float> points = new ArrayList<>(Arrays.asList(sx, sy));
            if (Math.abs(y - sy) >= 1) points.addAll(Arrays.asList(exit, sy, exit, y));
            if (Math.abs(y - ty) >= 1) points.addAll(Arrays.asList(enter, y, enter, ty));
            points.addAll(Arrays.asList(tx, ty));
            float[] flat = new float[points.size()]; for (int i = 0; i < flat.length; i++) flat[i] = points.get(i);
            out.lines.add(new Line(edge, false, flat));
        }
        return lowest;
    }
    private static float corridor(Layout out, Size size, Box from, Box to, float ty, float top, float floor, List<float[]> used) {
        float unit = size.unit, sy = from.middle(), best = -1;
        List<Box> between = new ArrayList<>(); List<Float> candidates = new ArrayList<>(Arrays.asList(sy, ty));
        for (Box box : out.boxes.values()) if (box.column > from.column && box.column < to.column) {
            between.add(box); candidates.add(box.y - size.gapY / 2); candidates.add(box.bottom() + size.gapY / 2);
        }
        for (float candidate : candidates) for (float shift : new float[]{0, 4 * unit, -4 * unit}) {
            float y = candidate + shift; boolean clear = y >= top && y <= floor && free(used, y, from.right(), to.x, 3 * unit);
            for (Box box : between) clear &= y <= box.y - 2 * unit || y >= box.bottom() + 2 * unit;
            if (!clear) continue;
            if (best < 0 || Math.abs(y - sy) + Math.abs(y - ty) < Math.abs(best - sy) + Math.abs(best - ty)) best = y;
            break;
        }
        return best;
    }
    private static boolean free(List<float[]> used, float y, float left, float right, float distance) {
        for (float[] line : used) if (Math.abs(line[0] - y) < distance && line[1] < right && left < line[2]) return false;
        return true;
    }
    /** Several links into one card arrive side by side, in the order of their sources. */
    private Map<Edge, Float> ports(Layout out, float unit) {
        Map<Edge, Float> ports = new HashMap<>();
        for (Node node : nodes) {
            List<Edge> incoming = new ArrayList<>(); for (Edge edge : edges) if (edge.to.equals(node.id)) incoming.add(edge);
            incoming.sort(Comparator.comparingDouble(edge -> out.boxes.get(edge.from).middle()));
            Box box = out.boxes.get(node.id); int count = incoming.size();
            float step = count < 2 ? 0 : Math.min(12 * unit, (box.h - 28 * unit) / (count - 1));
            for (int i = 0; i < count; i++) ports.put(incoming.get(i), box.middle() + (i - (count - 1) / 2f) * step);
        }
        return ports;
    }
}
