package com.chi.botsteam.android;

import android.app.Dialog;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.TextView;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.function.Consumer;
import java.util.function.Function;

/** Settings uses the full roster; each action is a single partial update, not a model edit. */
final class RoleAvailability {
    private RoleAvailability() {}

    interface Save { void write(JSONObject member, boolean enabled, Consumer<JSONObject> acknowledged, Runnable failed); }

    static boolean hasModel(JSONObject bot) {
        if (bot == null) return false;
        String provider = ChatState.string(bot, "provider_id").trim(), model = ChatState.string(bot, "model_id").trim();
        return !provider.isEmpty() && !model.isEmpty() && !(provider.equals("default") && model.equals("claude-sonnet-4"));
    }
    static Dialog show(NativeUi ui, String title, JSONArray bots, Function<String,String> name,
                       Function<JSONObject,String> state, boolean zh, Save save) {
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(16));
        TextView hint = ui.text(zh ? "只影响新任务。未配置模型的成员需先在电脑的「模型与角色」中选择模型。" : "Changes apply to new tasks only. For a member without a model, choose one in Models & roles on your computer.", 13, ui.dim);
        hint.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); content.addView(hint);
        LinearLayout rows = ui.column(0); content.addView(rows);
        boolean[] busy = {false};
        for (int i = 0; i < bots.length(); i++) {
            JSONObject employee = bots.optJSONObject(i); if (employee == null) continue;
            String id = ChatState.string(employee, "id"); if (id.isEmpty()) continue;
            LinearLayout row = ui.row(); rows.addView(row);
            LinearLayout labels = ui.column(0); labels.setPadding(0, ui.dp(8), ui.dp(8), ui.dp(8));
            labels.addView(ui.single(name.apply(id), 14.5f, ui.ink));
            JSONObject copy = employee.optJSONObject("preset_copy"), summary = copy == null ? null : copy.optJSONObject("summary");
            String bio = ChatState.string(summary, zh ? "zh" : "en");
            if (!bio.isEmpty()) labels.addView(ui.text(bio, 12.5f, ui.muted));
            TextView status = ui.text(state.apply(employee), 12.5f, ui.dim); labels.addView(status);
            row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
            boolean[] on = {employee.optBoolean("enabled")};
            boolean supported = employee.opt("enabled") instanceof Boolean;
            if (!supported) { status.setText(zh ? "请更新电脑端以管理启停" : "Update the computer app to manage availability"); continue; }
            TextView action = ui.button("", NativeUi.Kind.SUBTLE, () -> {});
            Runnable label = () -> { String verb = on[0] ? (zh ? "停用" : "Disable") : (zh ? "启用" : "Enable"); action.setText(verb); action.setContentDescription(verb + " · " + name.apply(id)); };
            label.run(); action.setEnabled(hasModel(employee));
            action.setOnClickListener(v -> {
                if (busy[0]) return;
                busy[0] = true; action.setEnabled(false);
                save.write(employee, !on[0], saved -> {
                    busy[0] = false; on[0] = saved.optBoolean("enabled"); status.setText(state.apply(saved)); label.run(); action.setEnabled(hasModel(saved));
                }, () -> { hint.setText(zh ? "未确认保存结果。请关闭并重新打开此面板核对，不会自动重试。" : "Save not confirmed. Close and reopen this panel to check. Nothing was retried."); });
            });
            row.addView(action);
        }
        Dialog sheet = ui.sheet(title, content, true); sheet.show(); return sheet;
    }
}
