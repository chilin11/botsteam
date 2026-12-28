package com.chi.botsteam.android;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** One stream's in-memory projection. Its cursor is never separated from its transcript. */
final class ChatState {
    final String project, conversation;
    /** The Bot of a direct chat synced on its own (version 1); empty otherwise. */
    final String employee;
    /** Version 1 sync of this chat; null with an older computer. */
    ChatSyncCoordinator sync;
    /** Deleted on the computer: still readable here, never asked for again. */
    boolean gone() { return sync != null && sync.gone(); }
    /** Only tasks and their summaries: the computer cannot fit the turns with work into one answer. */
    boolean summaryOnly;
    long lastRead;
    static final class ProjectData {
        final InboxSnapshot<JSONObject> permissions = new InboxSnapshot<>(), questions = new InboxSnapshot<>();

        /** One complete answer of /api/permissions or /api/questions by ID. */
        static Map<String, JSONObject> rows(JSONArray values, String project) throws Exception {
            Map<String, JSONObject> out = new LinkedHashMap<>();
            for (int i = 0; i < values.length(); i++) {
                JSONObject value = values.getJSONObject(i); String id = value.getString("id"), owner = string(value, "project_id");
                if (id.isEmpty() || string(value, "task_id").isEmpty() || string(value, "status").isEmpty() || !owner.isEmpty() && !owner.equals(project)
                        || out.put(id, value) != null) throw new java.io.IOException("Invalid inbox response");
            }
            return out;
        }
    }
    final ProjectData common;
    long cursor;
    boolean streamLimited, mobileGap;
    int taskSyncGeneration = -1;
    /** True once a task snapshot arrived; an empty transcript before that is "loading", not "empty". */
    boolean loaded, tasksFailed;
    /** The computer cannot send one of this chat's turns at all (TaskPage.tooLarge): no point in hurrying a retry. */
    boolean turnTooLarge;
    /** True once the event stream reached its replay boundary (or stopped for good before it). */
    boolean replayed, replayComplete;
    final ReplayCheck replay = new ReplayCheck();
    private long eventBytes;
    /**
     * stream_ready {after_id}: everything of this chat up to that ID was delivered. In a quiet chat
     * of a busy project it is far beyond the last event seen here, so a reconnect skips that stretch.
     */
    void ready(long through) { replayed = replayComplete = true; cursor = Math.max(cursor, through); }
    /** Written by the computer's SSE handler as literal text, not as a struct field. */
    private static final String THROUGH = "after_id";
    static long through(JSONObject ready) { return ready.optLong(THROUGH); }
    /** Rough upper bound of what this view keeps in memory (two bytes per character). */
    long bytes() {
        long total = eventBytes + (sync == null ? 0 : 2 * sync.bytes()); // once as events, once as text
        for (JSONObject task : tasks.values()) total += 2048 + 2L * (string(task, "description").length() + string(task, "result_summary").length());
        return total;
    }
    final LinkedHashMap<String, JSONObject> tasks = new LinkedHashMap<>();
    final LinkedHashMap<String, Run> runs = new LinkedHashMap<>();
    private final Map<String, List<Run>> runsByTask = new LinkedHashMap<>();
    long progressVersion, planVersion;

    List<Run> taskRuns(String id) {
        return runsByTask.getOrDefault(id, java.util.Collections.emptyList());
    }

    Run inspectionRun(JSONObject task) {
        String id = string(task, "id"), active = string(task, "run_id");
        // A replacement run may be in the snapshot before its first SSE event.
        if (!terminal(string(task, "status")) && !active.isEmpty()) return runs.get(id + ":" + active);
        List<Run> history = taskRuns(id);
        return history.isEmpty() ? null : history.get(history.size() - 1);
    }
    private final Map<String, StartupNotice> startupFailures = new LinkedHashMap<>();
    boolean startupSnapshotPending;
    final InboxSnapshot<JSONObject> permissions, questions;
    /** team_plan receipts keyed by the dispatching (parent) task, in event order. */
    final LinkedHashMap<String, List<JSONObject>> plans = new LinkedHashMap<>();
    final SteerState steering = new SteerState();
    ChatCatchup catchup;
    ChatState(String project) { this(project, "", new ProjectData()); }
    ChatState(String project, String conversation, ProjectData common) { this(project, conversation, "", common); }
    ChatState(String project, String conversation, String employee, ProjectData common) {
        this.project = project; this.conversation = conversation; this.employee = employee; this.common = common;
        permissions = common.permissions; questions = common.questions;
    }

    static String string(JSONObject object, String key) {
        return object == null || object.isNull(key) ? "" : object.optString(key, "");
    }
    static JSONObject json(String value) {
        try { return new JSONObject(value); } catch (Exception ignored) { return new JSONObject(); }
    }
    /**
     * One row per tool call, as web/activity.js merge(): the end event carries empty args, so the
     * start's command/path/pattern must survive it; a late replayed start never reopens an ended call.
     */
    static JSONObject mergeTool(JSONObject previous, JSONObject next) {
        if (previous == null) return next;
        boolean previousEnded = string(previous, "type").equals("tool_execution_end"), ended = string(next, "type").equals("tool_execution_end");
        JSONObject base = previousEnded && !ended ? previous : next, extra = base == previous ? next : previous;
        JSONObject args = new JSONObject(), first = extra.optJSONObject("args"), second = base.optJSONObject("args");
        try {
            for (JSONObject source : new JSONObject[]{first, second}) {
                if (source == null) continue;
                for (java.util.Iterator<String> keys = source.keys(); keys.hasNext(); ) { String key = keys.next(); args.put(key, source.get(key)); }
            }
            base.put("args", args);
            if (!base.has("toolItems") && extra.optJSONArray("toolItems") != null) base.put("toolItems", extra.optJSONArray("toolItems"));
        } catch (Exception ignored) { /* keep the newer payload as is */ }
        return base;
    }
    static boolean terminal(String status) {
        return status.equals("completed") || status.equals("failed") || status.equals("cancelled") || status.equals("interrupted");
    }
    void tasks(JSONArray values) {
        LinkedHashMap<String, JSONObject> replacement = new LinkedHashMap<>();
        for (int i = 0; i < values.length(); i++) {
            JSONObject task = values.optJSONObject(i);
            if (task != null && project.equals(string(task, "project_id")) && !string(task, "id").isEmpty()
                    && (conversation.isEmpty() || belongs(task, conversation, "", false))) replacement.put(string(task, "id"), task);
        }
        tasks.clear(); tasks.putAll(replacement); loaded = true;
    }
    /** Bounded history of this chat (empty and unused when the computer answers with full arrays). */
    final TaskPage window = new TaskPage();
    /** True once a bounded page arrived; false for an older computer's full snapshot. */
    boolean paged;
    /** An older computer's full snapshot: used as is, any bounded window is dropped. */
    void legacy(JSONArray values) { window.clear(); paged = false; tasks(values); }
    /** Bounded pages merged into the window, in read order; the transcript shows everything loaded. */
    void pages(List<JSONObject> values) { for (JSONObject value : values) window.apply(value); windowChanged(); }
    void windowChanged() {
        // A v1 window can shrink or be replaced after a history change. Legacy streams
        // also carry tasks outside the window, so only v1 owns these projections.
        if (sync != null && !tasks.isEmpty()) {
            java.util.Set<String> removed = new java.util.HashSet<>(tasks.keySet());
            removed.removeIf(window::has);
            if (!removed.isEmpty()) replay(removed, java.util.Collections.emptyList());
        }
        paged = true; tasks(window.list());
    }
    /** The Bot of a directoryless direct chat (its page scope); empty for project conversations. */
    String pageBot = "";
    boolean pageDirect;
    /** This chat's page query, or null when it is read in full (Loop/legacy views, other direct chats). */
    String pageQuery(String anchor, String id, int count) { return TaskPage.query(project, conversation, pageBot, pageDirect, anchor, id, count); }
    /** Absolute turn number when bounded history knows it; 0 otherwise. */
    int turnNumber(String task) { return paged ? window.ordinal(task) : 0; }
    /**
     * The conversation's default send target, as the desktop app picks it (web/app.js
     * conversationTarget): the newest root round's Bot when that round was a direct
     * (single-Bot) turn, otherwise "team". Null before any root round is known, so a
     * caller never guesses Team for a thread whose history has not loaded.
     */
    String latestRootTarget() {
        List<ConversationTarget.Round> rounds = new ArrayList<>();
        for (JSONObject task : tasks.values()) rounds.add(new ConversationTarget.Round(string(task, "parent_id"), string(task, "channel"),
                string(task, "conversation_id"), string(task, "created_at"), string(task, "mode"), string(task, "assigned_employee_id")));
        return ConversationTarget.latest(rounds, conversation);
    }
    boolean belongs(JSONObject task, String conversation, String bot, boolean direct) {
        if (task == null) return false;
        return direct ? string(task, "channel").equals("direct") && string(task, "assigned_employee_id").equals(bot)
                : !string(task, "channel").equals("direct") && string(task, "conversation_id").equals(conversation);
    }
    String root(String id) {
        String current = id;
        for (int i = 0; i < 40; i++) {
            JSONObject task = tasks.get(current);
            String parent = string(task, "parent_id");
            if (parent.isEmpty() || parent.equals(current) || !tasks.containsKey(parent)) return current;
            current = parent;
        }
        return current;
    }
    void event(JSONObject event) { event(StreamEvent.of(event)); }
    void event(StreamEvent event) {
        // Steer receipts are deduplicated on their own (SteerState), but they are history like any other event.
        if (event.id <= cursor && !event.type.startsWith("steer_")) return;
        if (event.id > cursor) { eventBytes += 128 + 2L * event.payload.length(); cursor = event.id; }
        project(event, false);
    }
    /** Rebuilds what these tasks' events produced, from these events alone. */
    void replay(java.util.Set<String> owned, List<StreamEvent> events) {
        runs.values().removeIf(run -> owned.contains(run.task));
        runsByTask.keySet().removeAll(owned);
        if (plans.keySet().removeAll(owned)) planVersion++;
        startupFailures.keySet().removeAll(owned); steering.entries.values().removeIf(entry -> owned.contains(entry.task));
        progressVersion++;
        for (StreamEvent event : events) project(event, true);
    }
    /** The live inbox half of a prompt event; the transcript may already hold the event itself. */
    void prompt(StreamEvent event) {
        InboxSnapshot<JSONObject> inbox = event.type.startsWith("permission_") ? permissions : questions; String id = string(event.data, "id");
        if (inbox.event(TaskPage.instant(event.time)) && !id.isEmpty()) inbox.rows.put(id, event.data);
    }
    /** A task here waits for the user, but its approval (or question) is not in the inbox. */
    boolean promptMissing(boolean permission) {
        for (JSONObject task : tasks.values()) {
            String phase = string(task, "phase"), id = string(task, "id"); boolean listed = false;
            if (terminal(string(task, "status")) || !(permission ? phase.equals("waiting_approval") : phase.equals("waiting_input") || phase.equals("waiting_question"))) continue;
            for (JSONObject row : (permission ? permissions : questions).rows.values()) listed |= string(row, "task_id").equals(id) && string(row, "status").equals("pending");
            if (!listed) return true;
        }
        return false;
    }
    /** Adds one event the caller has already ordered and deduplicated. History never touches the live inbox. */
    void project(StreamEvent event, boolean history) {
        long id = event.id;
        String type = event.type, task = event.task, runId = event.run, payload = event.payload;
        if (type.startsWith("steer_")) {
            if (steering.event(event)) {
                JSONObject owner = tasks.get(task);
                for (Run run : runs.values()) if (run.task.equals(task) || history && root(run.task).equals(root(task)) || !history && !conversation.isEmpty() || !history && owner != null && belongs(tasks.get(run.task),
                        string(owner, "conversation_id"), string(owner, "assigned_employee_id"), string(owner, "channel").equals("direct"))) run.speechBreak = true;
            }
            return;
        }
        if (type.startsWith("permission_") || type.startsWith("question_")) {
            Run interrupted = runs.get(task + ":" + runId);
            if (interrupted != null) interrupted.textBreak = true;
            if (!history) prompt(event);
            return;
        }
        if (type.equals("team_plan")) {
            // Durable Leader plan receipt (run_id is empty): the only source of real pipeline stages.
            JSONObject plan = event.data;
            if (!task.isEmpty() && plan.optJSONArray("tasks") != null && plan.optJSONArray("tasks").length() <= TeamStages.MAX_TASKS) {
                List<JSONObject> list = plans.get(task);
                if (list == null) { list = new ArrayList<>(); plans.put(task, list); }
                list.add(plan); planVersion++;
            }
            return;
        }
        if (!task.isEmpty() && runId.isEmpty() && type.equals("task_failed")) {
            StartupNotice startup = StartupNotice.from(event.data.optJSONObject("pre_run_failure"));
            if (startup != null && startupFailures.put(task, startup) == null && tasks.containsKey(task) && !"failed".equals(string(tasks.get(task), "status")))
                startupSnapshotPending = true;
            return;
        }
        if (task.isEmpty() || runId.isEmpty() || type.equals("mobile_event_omitted")) return;
        String key = task + ":" + runId;
        Run run = runs.get(key);
        if (run == null) {
            run = new Run(key, task, runId, event.first); runs.put(key, run);
            runsByTask.computeIfAbsent(task, ignored -> new ArrayList<>()).add(run);
            progressVersion++;
        }
        run.lastId = id; run.lastTime = event.time;
        if (run.time.isEmpty()) run.time = event.firstTime;
        // A step's own time starts after any wait for earlier steps, the chat or a run slot.
        if (run.started.isEmpty() && !(type.equals("task_phase") && QUEUE_PHASES.contains(string(event.data, "phase")))) run.started = event.firstTime;
        switch (type) {
            case "startup_phase": run.startupPhase = string(event.data, "phase"); break;
            case "run_ready": case "run_prompt_input": run.startupPhase = ""; break;
            case "todo_update": run.progress.checklist(event.data.optJSONArray("todos")); progressVersion++; break;
            case "model_observation": run.progress.observation(event.data.optJSONObject("run_speed")); progressVersion++; break;
            case "context_usage": run.progress.usage(event.data); progressVersion++; break;
            case "assistant_message_start": case "assistant_message_end":
                run.boundary(event.data.opt("index"), type.equals("assistant_message_end")); break;
            case "text_delta": case "thinking_delta": case "reasoning_delta":
                run.startupPhase = "";
                run.append(type.equals("text_delta") ? Kind.SPEECH : Kind.THOUGHT, payload, event.first, event.firstTime); break;
            case "thinking_summary":
                run.startupPhase = "";
                run.thought(event.data.optLong("first_event_id"), event.data.optLong("last_event_id"), event.data.optInt("chars_utf16"), event.data.optBoolean("available"), event.first, event.firstTime); break;
            case "run_starting": run.employee = payload; break;
            case "persist_round": {
                JSONObject progress = event.data;
                int round = progress.optInt("round"), limit = progress.optInt("max_rounds");
                if (round > 0 && round <= limit) {
                    run.persistRound = round + "/" + limit; run.textBreak = true; run.phase = "running";
                }
                break;
            }
            case "task_phase":
                run.phase = string(event.data, "phase");
                if (run.phase.equals("waiting_children")) run.textBreak = true;
                break;
            case "loop_reset_wait": {
                // The limited Run is closed; the computer starts the next one itself at resume_at.
                JSONObject wait = event.data;
                run.resetWait = LoopViews.quotaWait(string(wait, "code"), wait.optLong("reset_seconds"), string(wait, "resume_at"));
                run.phase = QUOTA_PHASE; run.textBreak = true; run.retry = null; run.retryActive = false; break;
            }
            case "model_fallback": case "model_fallback_skipped": {
                JSONObject f = event.data;
                String from = modelRef(f, "from_provider", "from_model"), to = modelRef(f, "to_provider", "to_model");
                String skipped = type.equals("model_fallback_skipped") ? string(f, "reason") : "";
                if (!from.isEmpty() && !to.isEmpty() && (!type.equals("model_fallback_skipped") || !skipped.isEmpty())) run.fallback = new String[]{from, to, string(f, "code"), skipped};
                break;
            }
            case "auto_retry_start": {
                JSONObject retry = event.data;
                run.retry = ProviderNotice.retry(string(retry, "category"), retry.opt("status"), string(retry, "detail"),
                        retry.opt("attempt"), retry.opt("max_attempts"), retry.opt("delay_ms")); run.retryActive = true; break;
            }
            case "auto_retry_end":
                run.retryActive = false;
                // A failed retry cycle may be followed by task_failed. Only keep its last observed start.
                if (!Boolean.FALSE.equals(event.data.opt("success"))) run.retry = null;
                break;
            case "image_generated": {
                GeneratedImage image = GeneratedImage.from(event.data, task, runId);
                if (image != null) run.images.putIfAbsent(image.id, image);
                break;
            }
            case "tool_execution_start": case "tool_execution_end":
                run.startupPhase = "";
                JSONObject tool = event.data; String call = string(tool, "toolCallId");
                // The version 1 projection names the state once, as the event's own type.
                if (!tool.has("type")) try { tool.put("type", type); } catch (org.json.JSONException impossible) { break; }
                if (!call.isEmpty()) { run.tool(call, id, event.time); run.tools.put(call, mergeTool(run.tools.get(call), tool)); run.toolsVersion++; } break;
            case "task_completed": case "task_failed": case "task_cancelled": case "task_interrupted":
                if (run.unconfirmed) break; // The first durable unconfirmed outcome is terminal.
                JSONObject result = event.data; run.status = type.substring(5); run.retryActive = false;
                JSONObject diagnosis = result.optJSONObject("pi_failure");
                if (type.equals("task_interrupted") && string(result, "outcome").equals("completion_unconfirmed")
                        && string(diagnosis, "source").equals("transport") && string(diagnosis, "code").equals("stdout_record_too_large")
                        && !result.has("reply") && (!result.has("status") || string(result, "status").equals("interrupted"))) {
                    run.unconfirmed = true;
                    run.captured = string(result, "captured_reply");
                }
                run.settledOrder = id; run.settledTime = run.lastTime;
                String reply = string(result, "reply");
                if (!reply.isEmpty()) run.reply = reply;
                // Only a successful terminal event can carry server-validated copy references.
                run.steerReports = type.equals("task_completed") && !reply.isEmpty()
                        && (!result.has("status") || string(result, "status").equals("completed")) ? result.optJSONObject("steer_reports") : null;
                if (type.equals("task_failed")) {
                    JSONObject f = result.optJSONObject("pi_failure");
                    run.failure = f == null ? ProviderNotice.legacyFailure(string(result, "summary"))
                            : ProviderNotice.failure(string(f, "source"), string(f, "code"), f.opt("status"), string(f, "detail"), f.opt("reset_seconds"));
                    // Retain only the legacy SSH marker for the existing reconnect action, never the error text.
                    run.summary = SshState.offlineSummary(string(result, "summary")) ? SshState.OFFLINE_PREFIX : "";
                    if (MemberTranscript.escalated(string(result, "summary")) && f == null) run.summary = string(result, "summary");
                } else {
                    run.summary = string(result, "summary"); run.retry = null; run.failure = null;
                }
                break;
            default: break;
        }
    }
    private static String modelRef(JSONObject f, String provider, String model) {
        String p = string(f, provider), m = string(f, model);
        return p.isEmpty() || m.isEmpty() || p.length() > 256 || m.length() > 256 ? "" : p + "/" + m;
    }
    List<JSONObject> active(String conversation, String bot, boolean direct) {
        List<JSONObject> result = new ArrayList<>();
        for (JSONObject task : tasks.values()) if (belongs(task, conversation, bot, direct) && !terminal(string(task, "status"))) result.add(task);
        return result;
    }
    JSONObject steerRoot(String conversation, String bot, boolean direct) {
        List<JSONObject> roots = new ArrayList<>();
        for (JSONObject task : tasks.values()) if (belongs(task, conversation, bot, direct) && string(task, "parent_id").isEmpty()
                && (string(task, "status").equals("running") || string(task, "status").equals("pending"))
                && task.optJSONObject("loop") == null && string(task, "loop_id").isEmpty()
                && !string(task, "phase").equals("cleanup_unknown") && !string(task, "phase").equals("waiting_cleanup")
                && !PlanFirst.awaiting(task)) roots.add(task); // a plan waiting for approval is decided, never steered
        roots.sort(Comparator.comparing((JSONObject task) -> string(task, "created_at")).thenComparing(task -> string(task, "id")));
        for (JSONObject task : roots) if (string(task, "phase").equals("waiting_children") || string(task, "status").equals("running")) return task;
        return roots.isEmpty() ? null : roots.get(0);
    }
    boolean teamHandover(String conversation) {
        boolean found = false;
        for (JSONObject task : tasks.values()) if (belongs(task, conversation, "", false) && string(task, "parent_id").isEmpty()
                && (string(task, "status").equals("running") || string(task, "status").equals("pending"))) {
            if (!string(task, "mode").equals("direct") || task.optJSONObject("loop") != null || !string(task, "loop_id").isEmpty()
                    || string(task, "phase").equals("cleanup_unknown") || string(task, "phase").equals("waiting_cleanup")) return false;
            found = true;
        }
        return found;
    }
    List<Message> messages(String conversation, String bot, boolean direct, boolean zh) { return messages(conversation, bot, direct, zh, false); }
    /**
     * The same rounds from the task snapshot alone, while the replay is still filling in the text:
     * requests plus each task's bounded summary, marked so it is never taken for the full reply.
     */
    List<Message> preview(String conversation, String bot, boolean direct, boolean zh) { return messages(conversation, bot, direct, zh, true); }
    private List<Message> messages(String conversation, String bot, boolean direct, boolean zh, boolean preview) {
        List<Message> out = new ArrayList<>();
        List<JSONObject> ordered = new ArrayList<>(tasks.values());
        ordered.sort(Comparator.comparing((JSONObject task) -> string(task, "created_at")).thenComparing(task -> string(task, "id")));
        // Index once, rather than walking every run and ancestor again for every round.
        Map<String, String> roots = new java.util.HashMap<>();
        Map<String, List<JSONObject>> tasksByRoot = new java.util.HashMap<>();
        Map<String, List<Run>> runsByRoot = new java.util.HashMap<>();
        for (JSONObject item : ordered) {
            String id = string(item, "id");
            String owner = roots.computeIfAbsent(id, this::root);
            tasksByRoot.computeIfAbsent(owner, ignored -> new ArrayList<>()).add(item);
        }
        if (!preview) for (Run run : runs.values()) runsByRoot.computeIfAbsent(roots.computeIfAbsent(run.task, this::root), ignored -> new ArrayList<>()).add(run);
        for (JSONObject task : ordered) {
            if (!string(task, "parent_id").isEmpty() || !belongs(task, conversation, bot, direct)) continue;
            String taskId = string(task, "id");
            String request = MobileFeatures.requestDisplay(string(task, "description"), zh);
            if (request.isEmpty()) request = string(task, "title");
            out.add(new Message("user:" + taskId, taskId, "", true, request, "", "", null).at(string(task, "created_at")));
            List<Run> turn = runsByRoot.getOrDefault(taskId, new ArrayList<>());
            turn.sort(Comparator.comparingLong(run -> run.firstId));
            Map<String, Run> latest = new LinkedHashMap<>();
            for (Run run : turn) latest.put(run.task, run);
            java.util.Set<String> represented = new java.util.HashSet<>();
            List<Message> spoken = new ArrayList<>();
            for (Run run : turn) {
                JSONObject owner = tasks.get(run.task);
                if (owner == null) continue;
                String status = run.status.isEmpty() ? string(owner, "status") : run.status;
                String ownerRun = string(owner, "run_id");
                boolean current = ownerRun.isEmpty() ? run == latest.get(run.task) : run.id.equals(ownerRun);
                boolean member = !direct && !run.task.equals(taskId);
                boolean prior = status.equals("failed") && run.status.isEmpty() && !current && run.fallback == null;
                String text = run.reply.isEmpty() ? run.text.toString() : run.reply;
                if (text.isEmpty() && !status.equals("failed")) text = run.summary;
                if (text.isEmpty() && member && current && status.equals("completed")) {
                    text = string(owner, "result_summary");
                    if (text.isEmpty()) text = string(owner.optJSONObject("handoff"), "headline");
                }
                if (text.isEmpty() && terminal(status) && run.tools.isEmpty() && run.images.isEmpty() && run.thinkingChars == 0 && run.fallback == null
                        && !run.unconfirmed && (!status.equals("failed") || prior)) continue;
                Message message = new Message(run.key, run.task, run.id, false, text, string(owner, "assigned_employee_id"), status, run)
                        .member(member).at(run.time.isEmpty() ? string(owner, "created_at") : run.time);
                // A Run closed by a quota wait is over once the next one took its place.
                message.historical = prior || run.resetWait != null && !current;
                if (status.equals("failed") && message.failure == null && !prior) message.failure = ProviderNotice.legacyFailure(string(owner, "result_summary"));
                if (!prior) represented.add(run.task);
                message.order = run.firstId;
                project(spoken, message, current ? owner : null);
            }
            spoken.sort(Comparator.comparingLong(m -> m.order));
            out.addAll(spoken);
            for (JSONObject member : tasksByRoot.get(taskId)) {
                String id = string(member, "id");
                if (represented.contains(id)) continue;
                String status = string(member, "status"), summary = string(member, "result_summary");
                if (latest.containsKey(id) && !status.equals("failed")) continue;
                if (preview) {
                    summary = previewText(summary);
                    if (summary.isEmpty() && terminal(status) && !status.equals("failed")) continue;
                }
                Message placeholder = new Message("task:" + id, id, string(member, "run_id"), false, status.equals("failed") ? "" : summary,
                        string(member, "assigned_employee_id"), status, null).member(!direct && !id.equals(taskId)).at(string(member, "created_at"));
                if (status.equals("failed")) {
                    if (placeholder.runId.isEmpty() && !latest.containsKey(id)) placeholder.startup = startupFailures.get(id);
                    if (placeholder.startup == null) placeholder.failure = ProviderNotice.legacyFailure(summary);
                }
                project(out, placeholder, member);
            }
        }
        if (preview) { for (Message row : out) row.preview = !row.user; return stretches(out); }
        return stretches(steering.messages(this, out, conversation, bot, direct));
    }
    /** A stopped task's saved summary opens with a bracketed marker line for the model, not for people. */
    private static String previewText(String summary) {
        String text = summary.trim();
        if (text.startsWith("[WIP]")) return "";
        return text.startsWith("[WIP;") ? text.substring(text.indexOf('\n') + 1).trim() : text;
    }
    /**
     * The main/direct Bot keeps one chat message per uninterrupted stretch of speech. A new
     * message starts only where another speaker or an instruction comes in between.
     */
    static List<Message> stretches(List<Message> rows) {
        List<Message> out = new ArrayList<>();
        Message first = null;
        List<Message> parts = null;
        for (Message row : rows) {
            // A steer can retire a tool-only live placeholder before any speech arrives.
            if (row.historical && !row.user && row.text.trim().isEmpty() && row.images.isEmpty()) continue;
            if (first != null && joinable(first, row)) {
                if (parts == null) { parts = new ArrayList<>(); parts.add(first); }
                parts.add(row);
            } else {
                if (first != null) out.add(parts == null ? first : join(parts));
                first = row; parts = null;
            }
        }
        if (first != null) out.add(parts == null ? first : join(parts));
        return out;
    }
    private static boolean joinable(Message a, Message b) {
        return !a.user && !b.user && !a.member && !b.member && a.steer == null && b.steer == null
                && a.run != null && a.run == b.run && a.task.equals(b.task) && a.runId.equals(b.runId);
    }
    private static Message join(List<Message> parts) {
        Message a = parts.get(0), b = parts.get(parts.size() - 1);
        List<GeneratedImage> images = new ArrayList<>();
        StringBuilder text = new StringBuilder();
        for (Message part : parts) {
            images.addAll(part.images);
            String speech = part.text.trim();
            if (speech.isEmpty()) continue;
            if (text.length() > 0) text.append("\n\n");
            text.append(speech);
        }
        Message joined = new Message(a.key, a.task, a.runId, false, text.toString(), b.employee, b.status, b.run).member(false).at(a.time);
        joined.parts = parts; joined.order = a.order;
        joined.images = images;
        joined.historical = b.historical; joined.failure = b.failure; joined.startup = b.startup;
        return joined;
    }
    private static void project(List<Message> out, Message message, JSONObject owner) {
        JSONObject handoff = owner == null ? null : owner.optJSONObject("handoff");
        int first = out.size();
        RunTranscript.add(out, message, string(handoff, "headline"), string(owner, "result_summary"));
        // Generated images close the reply of the Run that made them.
        if (message.run != null && out.size() > first) out.get(out.size() - 1).images = new ArrayList<>(message.run.images.values());
    }
    static String startupLabel(Run run, boolean zh, String fallback) {
        if (run == null || terminal(run.status)) return fallback;
        return switch (run.startupPhase) {
            case "spawning_process" -> zh ? "正在启动运行时进程…" : "Starting runtime process…";
            case "initializing_protocol" -> zh ? "正在初始化协议握手…" : "Initializing protocol handshake…";
            case "waiting_mcp" -> zh ? "正在准备 MCP 工具连接…" : "Preparing MCP tools…";
            case "resuming_session" -> zh ? "正在恢复历史会话…" : "Resuming existing session…";
            case "creating_session" -> zh ? "正在创建新会话…" : "Creating new session…";
            case "confirming_model" -> zh ? "正在确认模型配置…" : "Confirming model settings…";
            default -> fallback;
        };
    }
    static final class Run {
        final String key, task, id;
        final long firstId;
        final RunProgress progress = new RunProgress();
        String employee = "", phase = "", startupPhase = "", status = "", reply = "", summary = "", persistRound = "";
        final StringBuilder text = new StringBuilder();
        boolean unconfirmed;
        JSONObject steerReports;
        String captured = "";
        int thinkingChars; // The actual thinking text is stored only in its chronological segments.
        final Map<String, JSONObject> tools = new LinkedHashMap<>();
        long toolsVersion;
        /** Pictures this Run made, by image ID. */
        final Map<String, GeneratedImage> images = new LinkedHashMap<>();
        /** First observed event time of each tool call, for the execution-details timeline. */
        final Map<String, String> callTimes = new java.util.HashMap<>();
        /** First observed event order/time of each stretch; tool results update the original call. */
        final List<Segment> segments = new ArrayList<>();
        ProviderNotice retry, failure;
        /** Quota or rate-limit wait that closed this Run; null when none (or its details were not recognized). */
        LoopViews.QuotaWait resetWait;
        /** {from, to, code, skipped reason} of a same-Bot model fallback on this Run, or null. */
        String[] fallback;
        boolean retryActive;
        boolean truncated;
        boolean speechBreak;
        boolean textBreak;
        long messageIndex, settledOrder;
        String settledTime = "";
        long lastId;
        String time = "", lastTime = "", started = "";
        Run(String key, String task, String id, long firstId) { this.key = key; this.task = task; this.id = id; this.firstId = firstId; }
        boolean thinkingNow(Segment segment) {
            return segment != null && segment.kind == Kind.THOUGHT && !segments.isEmpty() && segments.get(segments.size() - 1) == segment
                    && !textBreak && !speechBreak && !retryActive && !phase.equals("waiting_children") && !phase.equals(QUOTA_PHASE);
        }
        void boundary(Object ordinal, boolean end) {
            if (!(ordinal instanceof Integer || ordinal instanceof Long)) return;
            long index = ((Number) ordinal).longValue();
            if (index < 1 || index < messageIndex) return;
            if (end || index != messageIndex) textBreak = true;
            messageIndex = index;
        }
        void append(Kind kind, String delta, long order, String time) {
            if (delta.isEmpty()) return;
            if (delta.length() > 4 * 1024 * 1024 - (kind == Kind.THOUGHT ? thinkingChars : text.length())) { truncated = true; return; }
            if (kind == Kind.THOUGHT) thinkingChars += delta.length(); else text.append(delta);
            Segment last = segments.isEmpty() ? null : segments.get(segments.size() - 1);
            if (speechBreak || textBreak || last == null || last.kind != kind) {
                last = new Segment(kind, order, time); last.messageIndex = messageIndex; segments.add(last);
            }
            speechBreak = textBreak = false;
            last.text.append(delta);
        }
        /** Thoughts the computer kept to itself: how much, and which stored events hold them. */
        void thought(long first, long last, int chars, boolean available, long order, String time) {
            if (first <= 0 || last < first || chars <= 0) return;
            thinkingChars = (int) Math.min(Integer.MAX_VALUE, (long) thinkingChars + chars);
            Segment open = segments.isEmpty() ? null : segments.get(segments.size() - 1);
            if (speechBreak || textBreak || open == null || open.kind != Kind.THOUGHT || open.ranges == null) {
                open = new Segment(Kind.THOUGHT, order, time); open.ranges = new ArrayList<>(); open.messageIndex = messageIndex; segments.add(open);
            }
            speechBreak = textBreak = false; open.chars += chars;
            long[] previous = open.ranges.isEmpty() ? null : open.ranges.get(open.ranges.size() - 1);
            if (previous != null && previous[1] + 1 == first && previous[2] == (available ? 1 : 0)) previous[1] = last;
            else open.ranges.add(new long[]{first, last, available ? 1 : 0});
        }
        void tool(String call, long order, String time) {
            textBreak = true;
            if (time != null && !time.isEmpty()) callTimes.putIfAbsent(call, time);
            if (tools.containsKey(call)) return;
            Segment last = segments.isEmpty() ? null : segments.get(segments.size() - 1);
            if (speechBreak || last == null || last.calls == null) { last = new Segment(Kind.TOOLS, order, time); segments.add(last); }
            speechBreak = false;
            last.calls.add(call);
        }
    }
    static final java.util.Set<String> QUEUE_PHASES = new java.util.HashSet<>(java.util.Arrays.asList(
            "waiting_dependency", "conversation_queue", "workspace_queue", "run_slot_queue", "dispatch_paused"));
    static final String QUOTA_PHASE = "waiting_quota_reset";
    enum Kind { SPEECH, THOUGHT, TOOLS }
    static final class Segment {
        final Kind kind;
        final StringBuilder text = new StringBuilder();
        final List<String> calls;
        final long order;
        final String time;
        long messageIndex;
        /** Thoughts left on the computer: {first event, last event, 1 = readable}, and their UTF-16 length. Null when text holds them. */
        List<long[]> ranges;
        long chars;
        Segment(Kind kind, long order, String time) { this.kind = kind; calls = kind == Kind.TOOLS ? new ArrayList<>() : null; this.order = order; this.time = time; }
    }
    static final class Message {
        final String key, task, runId, text, employee, status;
        final boolean user;
        final Run run;
        ProviderNotice failure;
        StartupNotice startup;
        boolean member;
        boolean historical;
        /** Built from the task snapshot's bounded summary while the full text is still being replayed. */
        boolean preview;
        /** Consecutive rows of one main/direct Run shown as a single message, in event order. */
        List<Message> parts;
        List<GeneratedImage> images = java.util.Collections.emptyList();
        String conclusion; // Non-null only for a member's settled delivery; text stays unabridged.
        long order;
        SteerState.Entry steer;
        String time = "";
        Message member(boolean value) { member = value; return this; }
        Message at(String value) { time = value; return this; }
        String notice(boolean zh) {
            if (historical || user) return "";
            if (preview) return !status.equals("failed") ? "" : zh ? "执行失败，正在读取原因…" : "Failed. Loading the reason…";
            if (run != null && run.unconfirmed) return zh
                    ? "结果待确认：Pi 的收尾记录超过限制，重试前请先检查工作区。"
                    : "Result unconfirmed: Pi’s closing record was too large. Check the workspace before retrying.";
            if (member && conclusion != null && status.equals("failed") && MemberTranscript.escalated(text)
                    && (failure == null || failure == ProviderNotice.UNKNOWN_FAILURE)) return ""; // Work escalated, not a provider failure.
            if (status.equals("failed") && startup != null) return startup.text(zh);
            ProviderNotice retry = run == null ? null : run.retry;
            String fallback = run == null || run.fallback == null ? "" : ProviderNotice.fallbackText(run.fallback[0], run.fallback[1], run.fallback[2], run.fallback[3], zh);
            if (!fallback.isEmpty() && (run.fallback[3].isEmpty() || !status.equals("failed"))) return fallback;
            if (!fallback.isEmpty()) return (failure == null ? ProviderNotice.UNKNOWN_FAILURE : failure).failureText(zh, retry) + "\n" + fallback;
            if (status.equals("failed")) return (failure == null ? ProviderNotice.UNKNOWN_FAILURE : failure).failureText(zh, retry);
            return retry == null || terminal(status) ? "" : retry.retryText(zh, run.retryActive);
        }
        Message(String key, String task, String runId, boolean user, String text, String employee, String status, Run run) {
            this.key = key; this.task = task; this.runId = runId; this.user = user; this.text = text;
            this.employee = employee; this.status = status; this.run = run;
            this.failure = run == null ? null : run.failure;
        }
    }
}
