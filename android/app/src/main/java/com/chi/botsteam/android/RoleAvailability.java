package com.chi.botsteam.android;

import android.app.Dialog;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.EditText;
import android.widget.TextView;
import org.json.JSONArray;
import org.json.JSONObject;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import java.util.function.Function;

/** Settings uses the full roster; each action is one partial update of that same Bot. */
final class RoleAvailability {
    private RoleAvailability() {}

    /** changes are written together and must all be read back from the saved profile. */
    interface Save { void write(JSONObject member, JSONObject changes, Consumer<JSONObject> acknowledged, Runnable failed); }
    private static final String FALLBACK_PROVIDER = "fallback_provider_id", FALLBACK_MODEL = "fallback_model_id";
    private static final String FALLBACK_FAST = "fallback_fast_mode", AUTO_COMPACT = "auto_compact";
    static final String FALLBACK_THINKING = "fallback_thinking_level";
    static JSONObject changes(Object... pairs) {
        JSONObject out = new JSONObject();
        try { for (int i = 0; i + 1 < pairs.length; i += 2) out.put((String) pairs[i], pairs[i + 1]); } catch (org.json.JSONException impossible) { throw new AssertionError(impossible); }
        return out;
    }
    /** True when every written field reads back unchanged (strings and booleans only). */
    static boolean confirmed(JSONObject changes, JSONObject saved) {
        if (saved == null) return false;
        for (java.util.Iterator<String> keys = changes.keys(); keys.hasNext(); ) { String key = keys.next(); if (!changes.opt(key).equals(saved.opt(key))) return false; }
        return true;
    }
    // ACP is an explicit role default, never a conversation override.
    static boolean modelChoice(boolean roleDefault, String provider) {
        return roleDefault || !"antigravity-acp".equals(provider);
    }
    /** The coordinator may use ACP as primary, but must not switch to it implicitly. */
    static boolean fallbackChoice(boolean coordinator, String primaryProvider, String primaryModel, String provider, String model) {
        return !provider.isEmpty() && !model.isEmpty() && !(provider.equals(primaryProvider) && model.equals(primaryModel))
                && !(coordinator && provider.equals("antigravity-acp"));
    }
    static java.util.List<String[]> fallbackChoices(JSONObject bot, JSONArray models) {
        java.util.List<String[]> out = new java.util.ArrayList<>();
        if (models == null) return out;
        String primaryProvider = ChatState.string(bot, "provider_id"), primaryModel = ChatState.string(bot, "model_id");
        for (int i = 0; i < models.length(); i++) {
            JSONObject model = models.optJSONObject(i);
            String provider = ChatState.string(model, "provider"), id = ChatState.string(model, "id"), label = ChatState.string(model, "name");
            if (!fallbackChoice(coordinator(bot), primaryProvider, primaryModel, provider, id)) continue;
            out.add(new String[]{provider, id, (label.isEmpty() || label.equals(id) ? id : label + " · " + id) + " · " + provider});
        }
        return out;
    }
    static boolean coordinator(JSONObject bot) {
        String duty = ChatState.string(bot, "role").trim();
        return "bot_leader".equals(ChatState.string(bot, "id")) || "leader".equalsIgnoreCase(duty) || "coordinator".equalsIgnoreCase(duty);
    }

    // A null profile preserves legacy groups; an explicit empty profile grants none.
    static String sshMCPHint(java.util.List<String> groups, boolean zh) {
        boolean files = groups == null || groups.contains("files"), shell = groups == null || groups.contains("shell");
        if (!files && !shell) return "";
        if (files && shell) return zh ? "SSH MCP · 远程文件和远程命令" : "SSH MCP · remote files and remote commands";
        if (files) return zh ? "SSH MCP · 远程文件" : "SSH MCP · remote files";
        return zh ? "SSH MCP · 远程命令" : "SSH MCP · remote commands";
    }

    static boolean hasModel(JSONObject bot) {
        return bot != null && hasModel(ChatState.string(bot, "provider_id"), ChatState.string(bot, "model_id"));
    }
    static boolean hasModel(String provider, String model) {
        provider = provider == null ? "" : provider.trim(); model = model == null ? "" : model.trim();
        return !provider.isEmpty() && !model.isEmpty() && !(provider.equals("default") && model.equals("claude-sonnet-4"));
    }
    static boolean canSetAutoCompact(JSONObject bot) {
        return bot != null && canSetAutoCompact(ChatState.string(bot, "provider_id"), ChatState.string(bot, "model_id"), bot.opt(AUTO_COMPACT));
    }
    /** Any configured model (Pi or Antigravity ACP) exposes the setting once the server reports it. */
    static boolean canSetAutoCompact(String provider, String model, Object autoCompact) {
        return hasModel(provider, model) && autoCompact instanceof Boolean;
    }
    static boolean canSetFallbackFast(JSONObject bot) {
        return bot != null && bot.opt(FALLBACK_FAST) instanceof Boolean && bot.optBoolean("fallback_fast_mode_supported", false);
    }
    /** Older computers omit the field; then fallback writes stay the original two fields. */
    static boolean canSetFallbackThinking(JSONObject bot) {
        return bot != null && canSetFallbackThinking(bot.opt(FALLBACK_THINKING), ChatState.string(bot, FALLBACK_PROVIDER), ChatState.string(bot, FALLBACK_MODEL));
    }
    static boolean canSetFallbackThinking(Object level, String provider, String model) {
        return level instanceof String && provider != null && !provider.trim().isEmpty() && model != null && !model.trim().isEmpty();
    }
    /** An empty saved level means the fallback model's own default; show which level that is when known. */
    static String fallbackThinkingLabel(String saved, List<String> supported, String modelDefault, boolean zh) {
        if (saved != null && !saved.isEmpty()) return MobileFeatures.thinkingLabel(saved, zh);
        if (supported == null || supported.isEmpty()) return MobileFeatures.thinkingLabel("", zh);
        String level = MobileFeatures.thinkingLabel(MobileFeatures.defaultThinking(supported, modelDefault), zh);
        return zh ? "默认(" + level + ")" : "Default (" + level + ")";
    }
    /** Level sent with a new fallback model: its own default; an unlisted model leaves the choice to the computer. */
    static String fallbackThinkingFor(String provider, String model, List<String> supported, String modelDefault) {
        if (provider == null || provider.isEmpty() || model == null || model.isEmpty() || supported == null || supported.isEmpty()) return "";
        return MobileFeatures.preferredThinking(supported, modelDefault, false, "");
    }
    /** The fallback model pair, plus its thinking level only when the computer reports that field. */
    static JSONObject fallbackChanges(JSONObject bot, JSONArray models, String provider, String model) {
        JSONObject out = changes(FALLBACK_PROVIDER, provider, FALLBACK_MODEL, model);
        if (bot == null || !(bot.opt(FALLBACK_THINKING) instanceof String)) return out;
        JSONObject info = provider.isEmpty() ? null : findModel(models, provider, model);
        try { out.put(FALLBACK_THINKING, fallbackThinkingFor(provider, model, info == null ? null : levels(info), ChatState.string(info, "defaultThinkingLevel"))); }
        catch (org.json.JSONException impossible) { throw new AssertionError(impossible); }
        return out;
    }
    static JSONObject findModel(JSONArray models, String provider, String id) {
        if (models == null) return null;
        for (int i = 0; i < models.length(); i++) {
            JSONObject model = models.optJSONObject(i);
            if (model != null && ChatState.string(model, "provider").equals(provider) && ChatState.string(model, "id").equals(id)) return model;
        }
        return null;
    }
    /** Reasoning levels a catalog model accepts (shared by the default and fallback model pickers). */
    static List<String> levels(JSONObject model) {
        if (model == null) return new java.util.ArrayList<>();
        Boolean reasoning = model.has("reasoning") && !model.isNull("reasoning") ? Boolean.valueOf(model.optBoolean("reasoning", true)) : null;
        List<String> declared = new java.util.ArrayList<>(); JSONArray list = model.optJSONArray("supportedThinkingLevels");
        if (list != null) for (int i = 0; i < list.length(); i++) declared.add(list.optString(i));
        Map<String, Boolean> mapping = new HashMap<>(); JSONObject map = model.optJSONObject("thinkingLevelMap");
        if (map != null) for (java.util.Iterator<String> keys = map.keys(); keys.hasNext(); ) { String key = keys.next(); mapping.put(key, !map.isNull(key)); }
        return MobileFeatures.supportedThinking(reasoning, declared, mapping);
    }
    static Dialog show(NativeUi ui, String title, JSONArray bots, JSONArray models, Function<String,String> name,
                       Function<JSONObject,String> state, boolean zh, Consumer<String> editModel, Save save) {
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(16));
        TextView hint = ui.text(zh ? "电脑上的 Bot 默认设置，只影响新任务。会话里单独选过的模型仍优先。" : "Bot defaults on the computer apply to new tasks. A conversation's own model selection still takes precedence.", 13, ui.dim);
        hint.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); content.addView(hint);
        LinearLayout rows = ui.column(0); content.addView(rows);
        boolean[] busy = {false};
        Runnable notConfirmed = () -> hint.setText(zh ? "未确认保存结果。请关闭并重新打开此面板核对，不会自动重试。" : "Save not confirmed. Close and reopen this panel to check. Nothing was retried.");
        for (int i = 0; i < bots.length(); i++) {
            JSONObject employee = bots.optJSONObject(i); if (employee == null) continue;
            String id = ChatState.string(employee, "id"); if (id.isEmpty()) continue;
            LinearLayout card = PhoneSettings.card(ui, rows, 10);
            LinearLayout row = ui.row(); card.addView(row);
            LinearLayout labels = ui.column(0); labels.setPadding(0, ui.dp(8), ui.dp(8), ui.dp(8));
            labels.addView(ui.single(name.apply(id), 14.5f, ui.ink));
            JSONObject copy = employee.optJSONObject("preset_copy"), summary = copy == null ? null : copy.optJSONObject("summary");
            String bio = ChatState.string(summary, zh ? "zh" : "en");
            if (!bio.isEmpty()) labels.addView(ui.text(bio, 12.5f, ui.muted));
            TextView status = ui.text(state.apply(employee), 12.5f, ui.dim); labels.addView(status);
            row.addView(labels, new LinearLayout.LayoutParams(0, -2, 1));
            boolean[] on = {employee.optBoolean("enabled")};
            boolean supported = employee.opt("enabled") instanceof Boolean;
            if (!supported) status.setText(zh ? "电脑端未提供启停控制" : "Availability controls are not available on this computer");
            TextView action = ui.button("", NativeUi.Kind.SUBTLE, () -> {});
            Runnable label = () -> { String verb = on[0] ? (zh ? "停用" : "Disable") : (zh ? "启用" : "Enable"); action.setText(verb); action.setContentDescription(verb + " · " + name.apply(id)); };
            label.run(); action.setEnabled(supported && hasModel(employee));
            action.setOnClickListener(v -> {
                if (busy[0]) return;
                busy[0] = true; action.setEnabled(false);
                save.write(employee, changes("enabled", !on[0]), saved -> {
                    busy[0] = false; on[0] = saved.optBoolean("enabled"); status.setText(state.apply(saved)); label.run(); action.setEnabled(hasModel(saved));
                }, notConfirmed);
            });
            if (supported) row.addView(action);
            String model = hasModel(employee) ? ChatState.string(employee, "model_id") + " · " + MobileFeatures.thinkingLabel(ChatState.string(employee, "thinking_level"), zh)
                    : zh ? "未设置模型" : "No model set";
            String modelTitle = zh ? "默认模型与推理" : "Default model & reasoning";
            LinearLayout modelRow = ui.sheetRow(ui.glyph("code", ui.muted, 17), modelTitle, model, false,
                    () -> { if (!busy[0]) editModel.accept(id); });
            modelRow.setContentDescription(name.apply(id) + " · " + modelTitle + ": " + model);
            card.addView(modelRow);
            if (canSetAutoCompact(employee)) addFlag(ui, card, employee, AUTO_COMPACT, zh ? "自动压缩上下文" : "Auto-compact context", zh, busy, save, notConfirmed);
            if (employee.opt(FALLBACK_MODEL) instanceof String) addFallback(ui, card, models, employee, name, zh, busy, save, notConfirmed);
        }
        Dialog sheet = ui.sheet(title, content, true); sheet.show(); return sheet;
    }
    private static void addFlag(NativeUi ui, LinearLayout parent, JSONObject employee, String field, String label, boolean zh,
                                boolean[] busy, Save save, Runnable failed) {
        JSONObject[] current = {employee};
        TextView button = ui.button("", NativeUi.Kind.GHOST, () -> {});
        Runnable render = () -> {
            boolean on = current[0].optBoolean(field);
            button.setText(label + " · " + (on ? (zh ? "开启" : "On") : (zh ? "关闭" : "Off")));
            button.setSelected(on);
        };
        button.setOnClickListener(view -> {
            if (busy[0]) return;
            busy[0] = true; button.setEnabled(false);
            save.write(current[0], changes(field, !current[0].optBoolean(field)), saved -> {
                busy[0] = false; current[0] = saved; render.run(); button.setEnabled(true);
            }, failed);
        });
        render.run(); parent.addView(button);
    }

    private static void addFallback(NativeUi ui, LinearLayout rows, JSONArray models, JSONObject employee, Function<String,String> name,
                                    boolean zh, boolean[] busy, Save save, Runnable notConfirmed) {
        String id = ChatState.string(employee, "id"), title = zh ? "备用模型" : "Fallback model", off = zh ? "关闭" : "Off";
        String[] selected = {ChatState.string(employee, FALLBACK_PROVIDER), ChatState.string(employee, FALLBACK_MODEL)};
        JSONObject[] current = {employee};
        TextView toggle = ui.button("", NativeUi.Kind.SUBTLE, () -> {}); rows.addView(toggle);
        Runnable label = () -> {
            String text = title + " · " + (selected[1].isEmpty() ? off : selected[0] + " / " + selected[1]);
            if (canSetFallbackThinking(current[0])) {
                JSONObject info = findModel(models, selected[0], selected[1]);
                text += " · " + (zh ? "推理 " : "Reasoning ") + fallbackThinkingLabel(ChatState.string(current[0], FALLBACK_THINKING),
                        info == null ? null : levels(info), ChatState.string(info, "defaultThinkingLevel"), zh);
            }
            toggle.setText(text);
            toggle.setContentDescription(name.apply(id) + " · " + toggle.getText());
        };
        label.run();
        LinearLayout picker = ui.column(0); rows.addView(picker); picker.setVisibility(View.GONE);
        LinearLayout thinking = ui.column(0); rows.addView(thinking);
        LinearLayout fast = ui.column(0); rows.addView(fast);
        Consumer<JSONObject> fillFast = saved -> {
            fast.removeAllViews();
            if (canSetFallbackFast(saved)) addFlag(ui, fast, saved, FALLBACK_FAST, zh ? "备用 GPT 快速模式" : "Fallback GPT Fast", zh, busy, save, notConfirmed);
        };
        // Chips list the fallback model's OWN levels; the primary model's level never applies to it.
        Consumer<JSONObject> fillThinking = new Consumer<JSONObject>() { @Override public void accept(JSONObject saved) {
            thinking.removeAllViews();
            if (!canSetFallbackThinking(saved)) return;
            JSONObject info = findModel(models, ChatState.string(saved, FALLBACK_PROVIDER), ChatState.string(saved, FALLBACK_MODEL));
            if (info == null) return;
            List<String> supported = levels(info);
            String level = ChatState.string(saved, FALLBACK_THINKING), shown = level.isEmpty() ? MobileFeatures.defaultThinking(supported, ChatState.string(info, "defaultThinkingLevel")) : level;
            LinearLayout chips = ui.row();
            for (String choice : supported) {
                boolean on = choice.equals(shown);
                TextView chip = ui.single(MobileFeatures.thinkingLabel(choice, zh), 13.5f, on ? ui.ink : ui.muted); chip.setGravity(Gravity.CENTER);
                chip.setPadding(ui.dp(14), 0, ui.dp(14), 0); if (on) chip.setTypeface(NativeUi.medium());
                ui.press(chip, on ? (ui.dark ? ui.outline(ui.active, ui.borderMedium, 17) : ui.shape(ui.active, 17)) : ui.outline(0, ui.borderSubtle, 17), 17);
                chip.setContentDescription(name.apply(id) + " · " + (zh ? "备用模型推理强度 " : "Fallback reasoning ") + chip.getText() + (on ? " ✓" : ""));
                chip.setSelected(on);
                chip.setOnClickListener(view -> {
                    if (busy[0] || on) return;
                    busy[0] = true; NativeHaptics.tick(view);
                    save.write(current[0], changes(FALLBACK_THINKING, choice), result -> {
                        busy[0] = false; current[0] = result; label.run(); accept(result);
                    }, notConfirmed);
                });
                LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, ui.dp(36)); params.rightMargin = ui.dp(6); chips.addView(chip, params);
            }
            HorizontalScrollView scroller = new HorizontalScrollView(ui.context); scroller.setHorizontalScrollBarEnabled(false); scroller.addView(chips);
            scroller.setPadding(0, ui.dp(4), 0, ui.dp(4));
            TextView caption = ui.text((zh ? "备用模型推理强度" : "Fallback reasoning") + (level.isEmpty() ? (zh ? " · 模型默认" : " · model default") : ""), 12.5f, ui.dim);
            caption.setPadding(0, ui.dp(6), 0, 0); thinking.addView(caption);
            thinking.addView(scroller, new LinearLayout.LayoutParams(-1, -2));
        } };
        fillThinking.accept(employee);
        fillFast.accept(employee);
        toggle.setOnClickListener(view -> {
            if (busy[0]) return;
            if (picker.getVisibility() == View.VISIBLE) { picker.setVisibility(View.GONE); return; }
            picker.removeAllViews();
            picker.addView(ui.text(zh ? "仅在主模型重试后仍遇限流、额度、服务/网络故障或模型不可用时，同一 Bot 换备用模型继续一次。以本轮实际工具和权限为准。"
                    : "The same Bot tries its fallback once if the primary still hits a limit, quota, outage, network error or missing model after retries. Tools and permissions come from the new run.", 13, ui.dim));
            java.util.List<String[]> choices = fallbackChoices(employee, models);
            choices.add(0, new String[]{"", "", off});
            if (models == null || models.length() == 0) picker.addView(ui.text(zh ? "未读取到已启用的模型。" : "No enabled models were loaded.", 13, ui.amber));
            EditText search = ui.field(zh ? "搜索备用模型" : "Search fallback models", 120);
            if (choices.size() > 8) picker.addView(search);
            LinearLayout list = ui.column(0); picker.addView(list);
            Runnable render = () -> {
                list.removeAllViews();
                String query = search.getText().toString().trim().toLowerCase(java.util.Locale.ROOT);
                int shown = 0;
                for (String[] choice : choices) {
                    if (!choice[2].toLowerCase(java.util.Locale.ROOT).contains(query)) continue;
                    if (shown++ >= 60) break;
                    list.addView(ui.sheetRow(null, choice[2], null, choice[0].equals(selected[0]) && choice[1].equals(selected[1]), () -> {
                        if (busy[0]) return;
                        picker.setVisibility(View.GONE);
                        if (choice[0].equals(selected[0]) && choice[1].equals(selected[1])) return;
                        busy[0] = true;
                        save.write(employee, fallbackChanges(current[0], models, choice[0], choice[1]), saved -> {
                            busy[0] = false; selected[0] = choice[0]; selected[1] = choice[1]; current[0] = saved; label.run(); fillThinking.accept(saved); fillFast.accept(saved);
                        }, notConfirmed);
                    }));
                }
            };
            search.addTextChangedListener(new TextWatcher() {
                @Override public void beforeTextChanged(CharSequence value, int start, int count, int after) {}
                @Override public void onTextChanged(CharSequence value, int start, int before, int count) { render.run(); }
                @Override public void afterTextChanged(Editable value) {}
            });
            render.run();
            picker.setVisibility(View.VISIBLE);
        });
    }
}
