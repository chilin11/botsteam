package com.chi.botsteam.android;

import android.annotation.SuppressLint;
import android.content.Context;
import android.graphics.Canvas;
import android.graphics.ComposePathEffect;
import android.graphics.CornerPathEffect;
import android.graphics.DashPathEffect;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.drawable.GradientDrawable;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewConfiguration;
import android.view.ViewGroup;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.function.UnaryOperator;

/** The "Dispatch diagram" section of one round in the background task sheet. */
@SuppressLint("ViewConstructor") // created in code only
final class DispatchDiagramView extends LinearLayout {
    /** What the reader chose for one round; it outlives the views, which every task update replaces. */
    static final class Place {
        private Boolean open;
        /** Saved dispatch number, not a list index: earlier batches can arrive during replay. */
        private int batch = -1;
        private int shownNumber = -1;
        private String issue = "";
        /** -1 shows the working (or waiting) card. */
        private int scroll = -1;
    }

    private final NativeUi ui;
    private final boolean zh, defaultOpen;
    private final List<DispatchDiagram> batches;
    private final Place place;
    private final UnaryOperator<String> role;
    private final Function<String, ChatState.Run> run;
    private final Consumer<String> inspect;
    private Graph graph;

    /** A round that handed nothing to a member has no diagram and gets no section. */
    static void add(LinearLayout card, NativeUi ui, boolean zh, List<DispatchDiagram> batches, Place place, boolean defaultOpen,
                    UnaryOperator<String> role, Function<String, ChatState.Run> run, Consumer<String> inspect, List<Runnable> updates) {
        if (batches.isEmpty()) return;
        DispatchDiagramView view = new DispatchDiagramView(ui, zh, batches, place, defaultOpen, role, run, inspect);
        card.addView(view, new LayoutParams(-1, -2));
        updates.add(() -> { if (view.graph != null) view.graph.updateRuns(); });
    }

    private DispatchDiagramView(NativeUi ui, boolean zh, List<DispatchDiagram> batches, Place place, boolean defaultOpen,
                                UnaryOperator<String> role, Function<String, ChatState.Run> run, Consumer<String> inspect) {
        super(ui.context); setOrientation(VERTICAL); setPadding(0, ui.dp(6), 0, 0);
        this.ui = ui; this.zh = zh; this.batches = batches; this.place = place; this.defaultOpen = defaultOpen; this.role = role; this.run = run; this.inspect = inspect;
        fill();
    }

    private void fill() {
        removeAllViews(); graph = null;
        boolean open = place.open == null ? defaultOpen : place.open;
        int last = batches.size() - 1, shown = last;
        for (int i = 0; i <= last; i++) if (batches.get(i).number == place.batch) { shown = i; break; }
        DispatchDiagram diagram = batches.get(shown); int total = diagram.total, running = diagram.running, attention = diagram.attention;
        if (place.shownNumber != diagram.number) { place.shownNumber = diagram.number; place.scroll = -1; place.issue = ""; }
        String title = zh ? "派发示意图" : "Dispatch diagram", count = zh ? total + " 项" : total + (total == 1 ? " task" : " tasks");
        if (last > 0 && !open) count = batch(diagram) + " · " + count; // An open section names it in the chooser.
        String signal = attention > 0 ? (zh ? attention + " 项需关注" : attention + (attention == 1 ? " needs attention" : " need attention"))
                : running > 0 ? (zh ? running + " 项执行中" : running + " working") : diagram.settled == total ? (zh ? "已结束" : "ended") : zh ? "等待执行" : "queued";
        LinearLayout head = ui.row(); head.setMinimumHeight(ui.dp(48)); head.setPadding(ui.dp(4), ui.dp(5), ui.dp(4), ui.dp(5));
        LinearLayout labels = ui.column(0); labels.addView(ui.strong(title, 14));
        TextView state = ui.text(count + " · " + signal, 12, attention > 0 ? ui.amber : running > 0 ? ui.accent : ui.muted); state.setPadding(0, ui.dp(3), ui.dp(4), 0);
        labels.addView(state); head.addView(labels, new LayoutParams(0, -2, 1));
        head.addView(ui.glyph(open ? "chevron_down" : "chevron_right", ui.dim, 15));
        head.setContentDescription(title + " · " + state.getText() + (open ? (zh ? " · 已展开" : " · expanded") : zh ? " · 已收起" : " · collapsed"));
        ui.press(head, 0, 8); head.setOnClickListener(view -> { place.open = !open; fill(); });
        LinearLayout bar = ui.row(); bar.addView(head, new LayoutParams(0, -2, 1)); addView(bar);
        if (!open) return;

        if (last > 0) addView(chooser(shown, last));
        FrameLayout panel = new FrameLayout(ui.context); panel.setBackground(ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 14) : ui.shape(ui.card, 14)); panel.setClipToOutline(true);
        Scroller scroller = new Scroller(ui.context, place); graph = new Graph(diagram);
        scroller.addView(graph, new FrameLayout.LayoutParams(-2, -2)); scroller.setFillViewport(true); // the graph centres itself: a centred child wider than the viewport would lose its left part
        scroller.reveal = graph::focus; scroller.setHorizontalFadingEdgeEnabled(true); scroller.setFadingEdgeLength(ui.dp(18));
        panel.addView(scroller, new FrameLayout.LayoutParams(-1, -2)); addView(panel, new LayoutParams(-1, -2));
        if (attention > 0) {
            TextView locate = ui.chip(zh ? "定位问题" : "Find issue", null, () -> {
                int index = diagram.issues.indexOf(diagram.node(place.issue));
                DispatchDiagram.Node node = diagram.issues.get((index + 1) % diagram.issues.size());
                place.issue = node.id;
                graph.reveal(node, scroller);
            });
            ui.press(locate, NativeUi.alpha(ui.amber, .12f), 16); locate.setTextColor(ui.amber);
            bar.addView(locate, new LayoutParams(-2, ui.dp(40)));
        }
        boolean rework = false; for (DispatchDiagram.Edge edge : diagram.edges) rework |= edge.kind == DispatchDiagram.Kind.REWORK;
        TextView hint = ui.text((zh ? "点按任务查看执行详情" : "Tap a task for its execution details") + (rework ? (zh ? " · 虚线为审查返工" : " · dashed lines are review fixes") : ""), 12, ui.dim);
        hint.setPadding(ui.dp(12), ui.dp(8), ui.dp(12), ui.dp(2)); addView(hint);
    }

    private String batch(DispatchDiagram diagram) { return zh ? "第 " + diagram.number + " 批" : "Batch " + diagram.number; }

    /** One dispatch at a time keeps a long round short. */
    private View chooser(int shown, int last) {
        Scroller scroller = new Scroller(ui.context, null); LinearLayout row = ui.row(); row.setPadding(0, 0, 0, ui.dp(8)); View[] selected = new View[1];
        for (int i = 0; i <= last; i++) {
            final int index = i; boolean on = i == shown;
            TextView chip = ui.single(batch(batches.get(i)), 13, on ? ui.ink : ui.muted); chip.setGravity(Gravity.CENTER); chip.setMinHeight(ui.dp(40)); chip.setPadding(ui.dp(14), 0, ui.dp(14), 0);
            if (on) { chip.setTypeface(NativeUi.medium()); selected[0] = chip; }
            ui.press(chip, on ? (ui.dark ? ui.active : ui.card) : 0, 20); chip.setSelected(on);
            chip.setOnClickListener(view -> { if (on) return; NativeHaptics.tick(view); place.batch = index == last ? -1 : batches.get(index).number; fill(); });
            row.addView(chip);
        }
        scroller.reveal = () -> new int[]{selected[0].getLeft(), selected[0].getRight()};
        scroller.addView(row, new FrameLayout.LayoutParams(-2, -2)); return scroller;
    }

    private int color(DispatchDiagram.State state) {
        return state == DispatchDiagram.State.RUNNING ? ui.running : state == DispatchDiagram.State.FAILED ? ui.rose : state.attention() ? ui.amber : state.ok() ? ui.emerald : ui.dim;
    }

    /**
     * Sideways scrolling inside the vertical sheet. The first clear direction of a drag decides:
     * mostly sideways stays here, anything else goes to the sheet, and neither can take over midway.
     */
    private static final class Scroller extends HorizontalScrollView {
        private final Place place;
        private final int slop;
        private float downX, downY;
        private boolean decided, vertical, placed, placing;
        /** Left and right edge of what should be on screen first; null for the start. */
        java.util.function.Supplier<int[]> reveal;
        Scroller(Context context, Place place) {
            super(context); this.place = place; slop = ViewConfiguration.get(context).getScaledTouchSlop(); setHorizontalScrollBarEnabled(false);
        }
        @Override public boolean dispatchTouchEvent(MotionEvent event) {
            int action = event.getActionMasked();
            if (action == MotionEvent.ACTION_DOWN) {
                downX = event.getX(); downY = event.getY(); vertical = false;
                decided = !canScrollHorizontally(1) && !canScrollHorizontally(-1);
                boolean handled = super.dispatchTouchEvent(event);
                if (!decided) getParent().requestDisallowInterceptTouchEvent(true);
                return handled;
            }
            if (!decided && action == MotionEvent.ACTION_MOVE) {
                float dx = Math.abs(event.getX() - downX), dy = Math.abs(event.getY() - downY);
                if (Math.max(dx, dy) > slop) {
                    decided = true; vertical = dy >= dx;
                    if (vertical) {
                        MotionEvent cancel = MotionEvent.obtain(event); cancel.setAction(MotionEvent.ACTION_CANCEL); super.dispatchTouchEvent(cancel); cancel.recycle();
                        getParent().requestDisallowInterceptTouchEvent(false);
                    }
                }
            }
            return vertical || super.dispatchTouchEvent(event);
        }
        @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
            super.onLayout(changed, left, top, right, bottom);
            if (placed || getWidth() == 0 || getChildCount() == 0) return;
            placed = placing = true;
            int[] focus = reveal == null ? null : reveal.get();
            if (place != null && place.scroll >= 0) scrollTo(place.scroll, 0);
            else if (focus != null && focus[1] > getWidth()) scrollTo(Math.min(focus[0], focus[1] - getWidth() + getHorizontalFadingEdgeLength()), 0);
            placing = false;
        }
        @Override protected void onScrollChanged(int left, int top, int oldLeft, int oldTop) {
            super.onScrollChanged(left, top, oldLeft, oldTop);
            if (placed && !placing && place != null) place.scroll = left;
        }
    }

    /** Lanes and task cards placed by the model's layout, with the links drawn underneath. */
    private final class Graph extends ViewGroup {
        private final DispatchDiagram diagram;
        private final TextView[] lanes;
        private final Map<String, View> cards = new HashMap<>();
        private final Map<String, View> arrows = new HashMap<>();
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final Path path = new Path();
        private DispatchDiagram.Layout layout;
        /** Centres a diagram narrower than the panel. */
        private int inset;

        Graph(DispatchDiagram diagram) {
            super(ui.context); this.diagram = diagram; setWillNotDraw(false);
            lanes = new TextView[diagram.lanes.size()];
            for (int i = 0; i < lanes.length; i++) {
                lanes[i] = ui.single(diagram.lanes.get(i), 11.5f, ui.dim); lanes[i].setTypeface(NativeUi.medium()); lanes[i].setLetterSpacing(.02f);
                lanes[i].setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); addView(lanes[i]);
            }
            for (DispatchDiagram.Node node : diagram.nodes) { View card = card(node); cards.put(node.id, card); addView(card); }
            updateRuns();
        }

        private View card(DispatchDiagram.Node node) {
            DispatchDiagram.State state = node.status.state; int tone = color(state);
            boolean busy = state == DispatchDiagram.State.RUNNING || state == DispatchDiagram.State.FAILED || state.attention();
            LinearLayout card = ui.column(0); card.setPadding(ui.dp(10), ui.dp(9), ui.dp(8), ui.dp(9));
            GradientDrawable back;
            if (node.reference) { back = ui.shape(0, 12); back.setStroke(Math.max(1, ui.dp(1)), ui.dim, ui.dp(4), ui.dp(3)); }
            else if (busy) back = ui.outline(NativeUi.alpha(tone, ui.dark ? .12f : .06f), NativeUi.alpha(tone, .6f), 12);
            else back = ui.outline(ui.dark ? ui.card : ui.cardSubtle, ui.borderMedium, 12);
            ui.press(card, back, 12);
            card.setOnClickListener(view -> { ChatState.Run current = run.apply(node.id); if (current != null) inspect.accept(current.key); });

            int faceSize = ui.dp(node.coordinator ? 30 : 26);
            BotAvatar face = new BotAvatar(ui.context, role.apply(node.employee));
            TextView name = ui.single(node.name, 13, ui.ink); name.setTypeface(NativeUi.medium());
            TextView status = ui.text(node.status.label, 12, state == DispatchDiagram.State.RUNNING ? ui.accent : busy || state.ok() ? tone : ui.muted);
            status.setLineSpacing(0, 1.15f); status.setMaxLines(node.coordinator ? 3 : 2); status.setEllipsize(TextUtils.TruncateAt.END);
            LinearLayout.LayoutParams faceParams = new LinearLayout.LayoutParams(faceSize, faceSize);
            View arrow = ui.glyph("chevron_right", ui.dim, 12); arrows.put(node.id, arrow);
            if (node.coordinator) {
                card.setGravity(Gravity.CENTER); card.setPadding(ui.dp(5), ui.dp(9), ui.dp(5), ui.dp(9));
                name.setGravity(Gravity.CENTER); name.setPadding(0, ui.dp(6), 0, ui.dp(3)); status.setGravity(Gravity.CENTER);
                card.addView(face, faceParams); card.addView(name, new LinearLayout.LayoutParams(-1, -2)); card.addView(status, new LinearLayout.LayoutParams(-1, -2)); card.addView(arrow);
            } else {
                LinearLayout top = ui.row(), labels = ui.column(0), bottom = ui.row(); labels.addView(name); String badge = node.badge(zh);
                if (!badge.isEmpty()) {
                    TextView kind = ui.single(badge, 11, node.reference ? ui.muted : ui.accent); kind.setTypeface(NativeUi.medium()); kind.setPadding(0, ui.dp(2), 0, 0); labels.addView(kind);
                }
                faceParams.rightMargin = ui.dp(7); top.addView(face, faceParams); top.addView(labels, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(top);
                TextView task = ui.text(node.title.isEmpty() ? (zh ? "未命名任务" : "Untitled task") : node.title.replaceAll("\\s+", " ").trim(), 12.5f, ui.ink);
                task.setLineSpacing(0, 1.2f); task.setMaxLines(2); task.setEllipsize(TextUtils.TruncateAt.END); task.setPadding(0, ui.dp(6), 0, ui.dp(6)); card.addView(task);
                card.addView(new View(ui.context), new LinearLayout.LayoutParams(1, 0, 1));
                View dot = ui.dot(tone, 7, false); LinearLayout.LayoutParams dotParams = new LinearLayout.LayoutParams(ui.dp(7), ui.dp(7)); dotParams.rightMargin = ui.dp(6);
                bottom.addView(dot, dotParams); bottom.addView(status, new LinearLayout.LayoutParams(0, -2, 1)); bottom.addView(arrow); card.addView(bottom);
            }
            for (int i = 0; i < card.getChildCount(); i++) card.getChildAt(i).setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
            return card;
        }

        /** The first event of a Run makes its card open details, without rebuilding the sheet. */
        void updateRuns() {
            for (DispatchDiagram.Node node : diagram.nodes) {
                View card = cards.get(node.id), arrow = arrows.get(node.id); boolean known = run.apply(node.id) != null;
                if (card.isClickable() == known && card.getContentDescription() != null) continue;
                card.setClickable(known); card.setFocusable(known);
                int visibility = known ? VISIBLE : GONE; if (arrow.getVisibility() != visibility) arrow.setVisibility(visibility);
                String description = description(node, known); if (!description.contentEquals(card.getContentDescription() == null ? "" : card.getContentDescription())) card.setContentDescription(description);
            }
        }
        private String description(DispatchDiagram.Node node, boolean known) {
            StringBuilder out = new StringBuilder(node.name); String badge = node.badge(zh);
            if (node.coordinator) out.append(zh ? "，调度" : ", coordinator"); else out.append(zh ? "，" : ", ").append(node.title);
            if (!badge.isEmpty()) out.append(zh ? "，" : ", ").append(badge);
            out.append(zh ? "，" : ", ").append(node.status.label);
            for (DispatchDiagram.Edge edge : diagram.edges) if (edge.to.equals(node.id)) {
                String relation = edge.kind == DispatchDiagram.Kind.REWORK ? (zh ? "审查返工：" : "review fixes from ") : edge.kind == DispatchDiagram.Kind.DEPENDENCY ? (zh ? "依赖：" : "depends on ") : zh ? "派工：" : "delegated by ";
                out.append(zh ? "；" : "; ").append(relation).append(diagram.node(edge.from).name).append(" · ").append(edge.signal.label);
            }
            if (known) out.append(zh ? "。查看执行详情" : ". View execution details");
            return out.toString();
        }
        void reveal(DispatchDiagram.Node node, Scroller scroll) {
            View card = cards.get(node.id);
            scroll.scrollTo(Math.max(0, card.getLeft() - (scroll.getWidth() - card.getWidth()) / 2), 0);
            card.requestRectangleOnScreen(new android.graphics.Rect(0, -ui.dp(8), card.getWidth(), card.getHeight() + ui.dp(8)), true);
            card.announceForAccessibility(card.getContentDescription());
        }
        int[] focus() {
            DispatchDiagram.Node found = diagram.focus();
            return found == null ? null : new int[]{cards.get(found.id).getLeft(), cards.get(found.id).getRight()};
        }

        @Override protected void onMeasure(int widthSpec, int heightSpec) {
            float scale = Math.max(1, Math.min(1.4f, getResources().getConfiguration().fontScale));
            int width = ui.dp(150 * scale), hub = ui.dp(84 * scale), free = MeasureSpec.makeMeasureSpec(0, MeasureSpec.UNSPECIFIED), height = 0, heading = 0;
            for (DispatchDiagram.Node node : diagram.nodes) {
                View card = cards.get(node.id); card.measure(MeasureSpec.makeMeasureSpec(node.coordinator ? hub : width, MeasureSpec.EXACTLY), free); height = Math.max(height, card.getMeasuredHeight());
            }
            for (TextView lane : lanes) { lane.measure(free, free); heading = Math.max(heading, lane.getMeasuredHeight()); }
            layout = diagram.layout(new DispatchDiagram.Size(getResources().getDisplayMetrics().density, width, hub, height, heading + ui.dp(8)));
            for (DispatchDiagram.Node node : diagram.nodes) {
                DispatchDiagram.Box box = layout.boxes.get(node.id);
                cards.get(node.id).measure(MeasureSpec.makeMeasureSpec(Math.round(box.w), MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(Math.round(box.h), MeasureSpec.EXACTLY));
            }
            for (int i = 0; i < lanes.length; i++) lanes[i].measure(MeasureSpec.makeMeasureSpec(Math.round(layout.lanes.get(i)[1]), MeasureSpec.EXACTLY), free);
            int needed = Math.round(layout.width), given = MeasureSpec.getMode(widthSpec) == MeasureSpec.EXACTLY ? Math.max(needed, MeasureSpec.getSize(widthSpec)) : needed;
            inset = (given - needed) / 2; setMeasuredDimension(given, Math.round(layout.height));
        }
        @Override protected void onLayout(boolean changed, int left, int top, int right, int bottom) {
            for (int i = 0; i < lanes.length; i++) place(lanes[i], layout.lanes.get(i)[0], ui.dp(12));
            for (DispatchDiagram.Node node : diagram.nodes) { DispatchDiagram.Box box = layout.boxes.get(node.id); place(cards.get(node.id), box.x, box.y); }
        }
        private void place(View view, float x, float y) {
            int left = inset + Math.round(x), top = Math.round(y); view.layout(left, top, left + view.getMeasuredWidth(), top + view.getMeasuredHeight());
        }

        @Override protected void onDraw(Canvas canvas) {
            super.onDraw(canvas); canvas.translate(inset, 0);
            // Quiet links first: a working or troubled one is never covered.
            for (DispatchDiagram.Route route : DispatchDiagram.Route.values()) for (DispatchDiagram.Line line : layout.lines) if (line.edge.signal.route == route) draw(canvas, line);
        }
        private void draw(Canvas canvas, DispatchDiagram.Line line) {
            float unit = getResources().getDisplayMetrics().density; float[] p = line.points; float x = p[p.length - 2], y = p[p.length - 1], end = x - 5 * unit;
            DispatchDiagram.Route route = line.edge.signal.route;
            paint.setColor(route == DispatchDiagram.Route.ACTIVE ? ui.running : route == DispatchDiagram.Route.ATTENTION ? ui.amber : route == DispatchDiagram.Route.FAILED ? ui.rose : NativeUi.alpha(ui.dim, .6f));
            paint.setStyle(Paint.Style.STROKE); paint.setStrokeWidth((route == DispatchDiagram.Route.IDLE ? 1.25f : 2) * unit);
            CornerPathEffect corners = line.curve ? null : new CornerPathEffect(8 * unit);
            DashPathEffect dash = line.edge.kind == DispatchDiagram.Kind.REWORK ? new DashPathEffect(new float[]{5 * unit, 3 * unit}, 0) : null;
            paint.setPathEffect(corners == null ? dash : dash == null ? corners : new ComposePathEffect(dash, corners));
            path.reset(); path.moveTo(p[0], p[1]);
            if (line.curve) { float middle = (p[0] + end) / 2; path.cubicTo(middle, p[1], middle, y, end, y); }
            else { for (int i = 2; i < p.length - 2; i += 2) path.lineTo(p[i], p[i + 1]); path.lineTo(end, y); }
            canvas.drawPath(path, paint);
            paint.setPathEffect(null); paint.setStyle(Paint.Style.FILL);
            path.reset(); path.moveTo(x - unit, y); path.lineTo(x - 7 * unit, y - 3.8f * unit); path.lineTo(x - 7 * unit, y + 3.8f * unit); path.close();
            canvas.drawPath(path, paint);
        }
    }
}
