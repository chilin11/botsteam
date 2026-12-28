package com.chi.botsteam.android;

import android.content.Context;
import android.view.View;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

/** One permission request above the composer: who asks for what, the time left and the decision. */
final class ApprovalCard {
    private ApprovalCard() {}

    interface Host {
        void resolve(JSONObject request, boolean allow, boolean persistent);
        void confirm(String title, String message, Runnable done);
        /** The deadline passed on screen; repeated when the card is shown or built again. */
        void expired(JSONObject request);
        /** The card changed its own height. */
        void resized();
        /** This phone's best estimate of the computer's clock. */
        long now();
    }

    /** @param ready decisions may be sent now; @param remote the project runs on an SSH host */
    static void fill(LinearLayout card, NativeUi ui, boolean zh, JSONObject value, String heading, boolean ready, boolean remote, Host host) {
        LinearLayout head = ui.row(); ImageView shield = ui.glyph("shield", ui.amber, 16); shield.setPadding(ui.dp(5), ui.dp(5), ui.dp(5), ui.dp(5));
        shield.setBackground(ui.shape(NativeUi.alpha(ui.amber, .14f), 13)); head.addView(shield, new LinearLayout.LayoutParams(ui.dp(26), ui.dp(26)));
        TextView title = ui.single(heading, 13.5f, ui.ink); title.setTypeface(NativeUi.medium()); title.setPadding(ui.dp(8), 0, ui.dp(8), 0);
        head.addView(title, new LinearLayout.LayoutParams(0, -2, 1)); card.addView(head); ui.gap(card, 6);
        String capability = PermissionModes.title(ChatState.string(value, "capability"), zh);
        TextView what = ui.mono(capability + " · " + ChatState.string(value, "resource"), 12, ui.muted); what.setTextIsSelectable(true); card.addView(what);
        String why = ChatState.string(value, "reason");
        if (!why.isEmpty()) { TextView reason = ui.text(why, 13, ui.muted); reason.setPadding(0, ui.dp(4), 0, 0); card.addView(reason); }
        // Remote projects execute as the SSH account on that host, not this computer's account.
        String runsAs = remote ? zh ? "操作以远端主机上的 SSH 账号执行，不在沙箱中。" : "Runs as your SSH account on the remote host, not inside a sandbox."
                : zh ? "操作以电脑当前账号执行，不是沙箱。" : "Runs as the computer account; not a sandbox.";
        card.addView(hint(ui, runsAs, ui.dim));
        // allowed_scopes ["once"] (e.g. a push or sudo approval) never offers a project-wide grant; older computers omit it.
        boolean project = PermissionModes.projectScopeAllowed(value);
        if (!project) card.addView(hint(ui, zh ? "此项操作只能逐次批准。" : "This can only be approved once at a time.", ui.dim));
        TextView note = hint(ui, "", ui.amber); note.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); card.addView(note);
        ui.gap(card, 10);

        TextView deny = ui.button(zh ? "拒绝" : "Deny", NativeUi.Kind.SUBTLE, () -> host.resolve(value, false, false));
        TextView always = !project ? null : ui.button(zh ? "本项目" : "Project", NativeUi.Kind.SUBTLE, () -> host.confirm(zh ? "持续授权此项目？" : "Allow for this project?",
                capability + "\n" + (zh ? "后续操作将按保存的项目策略自动放行，可在输入框下方的「项目权限」中撤销。" : "Future operations use the saved project policy. Revoke it under Project permissions below the composer."),
                () -> host.resolve(value, true, true)));
        TextView once = ui.button(zh ? "允许一次" : "Allow once", NativeUi.Kind.PRIMARY, () -> host.resolve(value, true, false));
        TextView[] buttons = always == null ? new TextView[]{deny, once} : new TextView[]{deny, always, once};
        LinearLayout actions = ui.row();
        for (int i = 0; i < buttons.length; i++) {
            TextView action = buttons[i]; enable(action, ready); action.setTextSize(13); action.setPadding(ui.dp(6), 0, ui.dp(6), 0);
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(0, ui.dp(40), 1); if (i < buttons.length - 1) params.rightMargin = ui.dp(6);
            actions.addView(action, params);
        }
        card.addView(actions);

        String deadline = ChatState.string(value, "expires_at");
        if (ApprovalTimer.secondsLeft(deadline, host.now()) == ApprovalTimer.NONE) { note.setVisibility(View.GONE); return; }
        Countdown countdown = new Countdown(ui.context);
        countdown.setIncludeFontPadding(false); countdown.setSingleLine(true); countdown.setTextSize(12); countdown.setFontFeatureSettings("tnum");
        head.addView(countdown);
        countdown.tick = () -> {
            int left = ApprovalTimer.secondsLeft(deadline, host.now()); String text = ApprovalTimer.note(left, zh);
            countdown.setText(ApprovalTimer.text(left, zh)); countdown.setTextColor(left == 0 ? ui.rose : left <= 30 ? ui.amber : ui.dim);
            if (!text.contentEquals(note.getText())) note.setText(text);
            int shown = text.isEmpty() ? View.GONE : View.VISIBLE;
            if (note.getVisibility() != shown) { note.setVisibility(shown); host.resized(); }
            // Denying stays possible: it can only confirm what the deadline already did.
            enable(once, ready && left > 0); if (always != null) enable(always, ready && left > 0);
            if (left > 0) return true;
            host.expired(value); return false;
        };
        note.setVisibility(View.GONE); countdown.tick.getAsBoolean();
    }
    private static TextView hint(NativeUi ui, String text, int color) {
        TextView view = ui.text(text, 11, color); view.setPadding(0, ui.dp(4), 0, 0); return view;
    }
    private static void enable(TextView button, boolean enabled) { button.setEnabled(enabled); button.setAlpha(enabled ? 1f : .5f); }

    /** Repaints itself once a second while it is on screen; a hidden or removed card costs nothing. */
    @android.annotation.SuppressLint("ViewConstructor")
    private static final class Countdown extends TextView {
        java.util.function.BooleanSupplier tick;
        private final Runnable beat = this::beat;
        Countdown(Context context) { super(context); }
        private void beat() { removeCallbacks(beat); if (tick.getAsBoolean()) postDelayed(beat, 1000); }
        @Override protected void onWindowVisibilityChanged(int visibility) {
            super.onWindowVisibilityChanged(visibility);
            removeCallbacks(beat);
            if (visibility == VISIBLE) post(beat);
        }
        @Override protected void onDetachedFromWindow() { removeCallbacks(beat); super.onDetachedFromWindow(); }
    }
}
