package com.chi.botsteam.android;

import android.annotation.SuppressLint;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.function.Supplier;

/** The lifetime of these rows is one open run sheet. A new snapshot can replace the run itself. */
@SuppressLint("ViewConstructor")
final class ExecutionDetail extends LinearLayout {
    interface Render {
        View summary(ChatState.Run run);
        View thought(ChatState.Run run, ChatState.Segment segment, boolean live);
        View tool(String task, String call, String key, JSONObject tool, String time);
    }
    final LinearLayout header, progress;
    final RowStamp heading = new RowStamp(), metrics = new RowStamp();
    private final RowStamp summaryStamp = new RowStamp(), timelineStamp = new RowStamp();
    private final boolean zh;
    private final LinearLayout summary, timeline;
    private final TextView filter, empty, clipped;
    private final List<RowStamp> stamps = new ArrayList<>();
    private int issues, revision;
    private boolean onlyIssues;

    ExecutionDetail(NativeUi ui, boolean zh) {
        super(ui.context); this.zh = zh;
        setOrientation(VERTICAL); setPadding(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(24));
        header = ui.column(0); progress = ui.column(0); summary = ui.column(0); timeline = ui.column(0);
        addView(header); addView(progress); addView(summary);
        filter = ui.chip("", null, () -> { onlyIssues = !onlyIssues; applyFilter(); });
        filter.setMinHeight(ui.dp(40)); filter.setTextColor(ui.amber); ui.setStartIcon(filter, "warning", ui.amber, 15);
        LayoutParams params = new LayoutParams(-2, -2); params.bottomMargin = ui.dp(8); addView(filter, params);
        addView(timeline);
        empty = ui.text(zh ? "此任务暂无可用的执行记录。" : "No execution records for this task yet.", 13.5f, ui.dim);
        empty.setPadding(0, ui.dp(10), 0, 0); addView(empty);
        clipped = ui.text(zh ? "预览超过手机端上限，已截断；完整记录请在电脑端查看。" : "Preview exceeded the mobile limit; see the computer for the full record.", 12, ui.amber);
        clipped.setPadding(0, ui.dp(10), 0, 0); addView(clipped);
    }

    void changed() { revision++; }

    static boolean issue(JSONObject tool) {
        if (tool == null || "tool_execution_start".equals(ChatState.string(tool, "type"))) return false;
        return tool.optBoolean("isError") || tool.optBoolean("outcomeUnconfirmed") || tool.optBoolean("resultIncomplete")
                || tool.optInt("exitCode", 0) != 0 || tool.optInt("batchComplete", 0) < tool.optInt("batchItems", 0);
    }

    void bind(ChatState.Run run, boolean live, Set<String> expanded, Render render) {
        if (summaryStamp.changed(run, run.toolsVersion)) {
            summary.removeAllViews();
            if (!run.tools.isEmpty()) summary.addView(render.summary(run));
        }
        clipped.setVisibility(run.truncated ? VISIBLE : GONE);
        empty.setVisibility(progress.getChildCount() == 0 && run.thinkingChars == 0 && run.tools.isEmpty() ? VISIBLE : GONE);
        ChatState.Segment tail = run.segments.isEmpty() ? null : run.segments.get(run.segments.size() - 1);
        boolean thinking = live && run.thinkingNow(tail);
        if (!timelineStamp.changed(run, run.toolsVersion, run.thinkingChars, thinking, revision)) return;
        int index = 0; issues = 0;
        for (ChatState.Segment segment : run.segments) {
            if (segment.kind == ChatState.Kind.THOUGHT) {
                boolean current = thinking && segment == tail;
                boolean open = expanded.contains(run.key + ":thought:" + segment.order);
                put(index++, false, () -> render.thought(run, segment, current), segment, current, open, segment.chars,
                        open ? segment.text.length() : 0, open && segment.ranges != null ? revision : 0);
            } else if (segment.calls != null) for (String call : segment.calls) {
                JSONObject tool = run.tools.get(call);
                String key = run.key + ":" + call, time = run.callTimes.getOrDefault(call, segment.time);
                boolean problem = issue(tool); if (problem) issues++;
                // A late start can supply missing arguments on the already-recorded end object.
                put(index++, problem, () -> render.tool(run.task, call, key, tool, time), key, tool, tool.optJSONObject("args"),
                        tool.optJSONArray("toolItems"), time, expanded.contains(key));
            }
        }
        if (index < stamps.size()) {
            timeline.removeViews(index, stamps.size() - index); stamps.subList(index, stamps.size()).clear();
        }
        if (issues == 0) onlyIssues = false;
        applyFilter();
    }

    private void put(int index, boolean problem, Supplier<View> create, Object... fields) {
        if (index == stamps.size()) stamps.add(new RowStamp());
        if (!stamps.get(index).changed(fields)) return;
        if (index < timeline.getChildCount()) timeline.removeViewAt(index);
        View row = create.get(); row.setTag(problem); timeline.addView(row, index);
    }

    private void applyFilter() {
        filter.setVisibility(issues == 0 ? GONE : VISIBLE);
        if (issues > 0) {
            String text = onlyIssues ? (zh ? "显示全部记录" : "Show all records")
                    : zh ? "只看异常 · " + issues : "Issues only · " + issues;
            if (!text.contentEquals(filter.getText())) filter.setText(text);
            filter.setSelected(onlyIssues);
        }
        for (int i = 0; i < timeline.getChildCount(); i++) {
            View row = timeline.getChildAt(i);
            row.setVisibility(onlyIssues && !Boolean.TRUE.equals(row.getTag()) ? GONE : VISIBLE);
        }
    }
}
