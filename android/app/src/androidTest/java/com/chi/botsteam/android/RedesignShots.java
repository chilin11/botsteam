package com.chi.botsteam.android;

import android.app.Activity;
import android.app.Dialog;
import android.app.Instrumentation;
import android.content.Intent;
import android.graphics.Bitmap;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.ScrollView;
import android.widget.TextView;

import java.io.File;
import java.io.FileOutputStream;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.BooleanSupplier;

/**
 * Emulator-only visual walkthrough for the redesign (instrumentation arg {@code shots=day|night}).
 * Talks to an offline fixture server given by {@code origin} (private LAN IPv4, e.g. the emulator
 * host alias 10.0.2.2); never a real backend. Screenshots go to files/native-acceptance/shots/.
 */
final class RedesignShots {
    private final Instrumentation host;
    private final String mode, origin, lang;
    private Activity activity;
    private File out;

    RedesignShots(Instrumentation host, String mode, String origin, String lang) {
        this.host = host; this.mode = mode; this.origin = origin; this.lang = lang == null ? "zh" : lang;
    }

    String run() throws Exception {
        if (host.getTargetContext().getResources().getBoolean(R.bool.ui_chinese) != lang.equals("zh"))
            throw new AssertionError("Set the emulator app locale to the requested screenshot language first: " + lang);
        out = new File(host.getTargetContext().getFilesDir(), "native-acceptance/shots"); out.mkdirs();
        NativeUi.setThemeMode(host.getTargetContext(), mode);
        new CredentialStore(host.getTargetContext()).clear(); new DraftStore(host.getTargetContext()).clear();
        host.getTargetContext().getSharedPreferences("sidebar", 0).edit().remove("tab").commit();
        activity = host.startActivitySync(new Intent(host.getTargetContext(), MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
        try {
            await(() -> field("connectButton", TextView.class).isEnabled());
            onMain(() -> { field("urlInput", EditText.class).setText(origin); field("tokenInput", EditText.class).setText("fixture-token-not-a-credential"); });
            Thread.sleep(300); capture("connect");
            onMain(() -> field("connectButton", TextView.class).performClick());
            String recent = lang.equals("zh") ? "最近" : "Recent", projects = lang.equals("zh") ? "项目" : "Projects";
            await(() -> inDrawer(recent) != null && inDrawer(recent).isSelected());
            Thread.sleep(700); capture("drawer");
            onMain(() -> click(inDrawer("Bots")));
            await(() -> inDrawer("Bots") != null && inDrawer("Bots").isSelected()); capture("drawer-bots");
            onMain(() -> click(inDrawer(projects)));
            await(() -> inDrawer("王者荣耀网页游戏") != null); capture("drawer-projects");
            onMain(() -> click(inDrawer("王者荣耀网页游戏")));
            await(() -> allText().contains("小地图"));
            Thread.sleep(2500); capture("chat");
            onMain(() -> field("messageScroll", ScrollView.class).scrollTo(0, 0)); Thread.sleep(500); capture("chat-top");
            onMain(() -> { ScrollView scroll = field("messageScroll", ScrollView.class); scroll.scrollTo(0, scroll.getChildAt(0).getHeight() / 3); });
            Thread.sleep(500); capture("chat-middle");
            onMain(() -> invoke("backgroundTasks")); Thread.sleep(1800); capture("tasks");
            onMain(() -> { Dialog sheet = field("tasksSheet", Dialog.class); ScrollView scroll = findScroll(sheet.getWindow().getDecorView()); if (scroll != null) scroll.scrollTo(0, scroll.getHeight()); });
            Thread.sleep(500); capture("tasks-2");
            onMain(() -> invoke("closeTasks"));
            onMain(() -> invokeWith("activityDetails", new Class<?>[]{String.class}, "task_b1:run_b1")); Thread.sleep(800); capture("details");
            onMain(() -> invoke("closeDetail"));
            onMain(() -> invoke("goBack")); Thread.sleep(400);
            onMain(() -> click(byDescription("设置", "Settings")));
            Thread.sleep(600); capture("settings");
            // Theme switch applies in place (no reconnect); flip to the other palette and back.
            boolean zh = lang.equals("zh"); String other = mode.equals("day") ? (zh ? "夜间" : "Night") : (zh ? "日间" : "Day"), back = mode.equals("day") ? (zh ? "日间" : "Day") : (zh ? "夜间" : "Night");
            onMain(() -> click(findText(other))); Thread.sleep(700); capture("settings-switched");
            onMain(() -> click(findText(back))); Thread.sleep(500);
            onMain(() -> invoke("goBack")); Thread.sleep(300);
            onMain(() -> invokeWith("openDrawer", new Class<?>[]{boolean.class}, false)); Thread.sleep(400);
            onMain(() -> click(byDescription("文件", "Files")));
            await(() -> findText("engine.ts") != null); Thread.sleep(500); capture("files");
            onMain(() -> click(findText("engine.ts")));
            await(() -> allText().contains("Deterministic")); Thread.sleep(500); capture("file");
            onMain(() -> click(findText("Diff")));
            await(() -> allText().contains("Cooldowns")); Thread.sleep(500); capture("diff");
            onMain(() -> invoke("goBack")); onMain(() -> invoke("goBack")); Thread.sleep(300);
            fixture("/fixture/inbox-on");
            onMain(() -> invokeWith("refreshScope", new Class<?>[]{boolean.class}, true));
            await(() -> allText().contains("允许一次") || allText().contains("Allow once")); Thread.sleep(800); capture("inbox");
            fixture("/fixture/inbox-off");
            return "OK: redesign shots " + mode + " " + lang + " → " + out;
        } finally {
            Activity current = activity; activity = null;
            if (current != null) host.runOnMainSync(current::finish);
        }
    }

    /** Toggles fixture-only state on the offline server (never a real backend). */
    private void fixture(String path) throws Exception {
        java.net.HttpURLConnection connection = (java.net.HttpURLConnection) new java.net.URL(origin + path).openConnection();
        try { if (connection.getResponseCode() != 200) throw new AssertionError("Fixture toggle failed: " + path); } finally { connection.disconnect(); }
    }
    private void capture(String name) throws Exception {
        onMain(() -> secure(false)); host.waitForIdleSync(); Thread.sleep(250);
        Bitmap image = host.getUiAutomation().takeScreenshot();
        try {
            if (image == null) throw new AssertionError("Screenshot unavailable");
            try (FileOutputStream stream = new FileOutputStream(new File(out, mode + "-" + lang + "-" + name + ".png"))) { image.compress(Bitmap.CompressFormat.PNG, 100, stream); }
        } finally { if (image != null) image.recycle(); onMain(() -> secure(true)); }
    }
    private void secure(boolean on) {
        for (String name : new String[]{"detailSheet", "tasksSheet"}) {
            Dialog sheet = field(name, Dialog.class);
            if (sheet != null && sheet.getWindow() != null) { if (on) sheet.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE); else sheet.getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE); }
        }
        if (on) activity.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE); else activity.getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }
    private static ScrollView findScroll(View view) {
        if (view instanceof ScrollView) return (ScrollView) view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) { ScrollView found = findScroll(((ViewGroup) view).getChildAt(i)); if (found != null) return found; }
        return null;
    }
    private void click(View target) {
        if (target == null) throw new AssertionError("Missing click target: " + allText());
        while (!target.isClickable() && target.getParent() instanceof View) target = (View) target.getParent();
        target.performClick();
    }
    private TextView inDrawer(String value) { return field("drawerOpen", Boolean.class) ? DrawerViews.text(field("drawer", View.class), value) : null; }
    private TextView findText(String value) { View view = find(activity.getWindow().getDecorView(), value, false); return view instanceof TextView ? (TextView) view : null; }
    private View byDescription(String... values) { for (String value : values) { View view = find(activity.getWindow().getDecorView(), value, true); if (view != null) return view; } return null; }
    private static View find(View view, String value, boolean description) {
        if (description ? value.contentEquals(view.getContentDescription() == null ? "" : view.getContentDescription()) : view instanceof TextView && value.contentEquals(((TextView) view).getText())) return view;
        if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) { View child = find(((ViewGroup) view).getChildAt(i), value, description); if (child != null) return child; }
        return null;
    }
    private String allText() { StringBuilder text = new StringBuilder(); collect(activity.getWindow().getDecorView(), text); return text.toString(); }
    private static void collect(View view, StringBuilder text) { if (view instanceof TextView) text.append(((TextView) view).getText()).append('\n'); if (view instanceof ViewGroup) for (int i = 0; i < ((ViewGroup) view).getChildCount(); i++) collect(((ViewGroup) view).getChildAt(i), text); }
    private <T> T field(String name, Class<T> type) { try { Field field = MainActivity.class.getDeclaredField(name); field.setAccessible(true); return type.cast(field.get(activity)); } catch (Exception error) { throw new RuntimeException(error); } }
    private void invoke(String method) { invokeWith(method, new Class<?>[0]); }
    private void invokeWith(String method, Class<?>[] types, Object... args) { try { Method call = MainActivity.class.getDeclaredMethod(method, types); call.setAccessible(true); call.invoke(activity, args); } catch (Exception error) { throw new RuntimeException(error); } }
    private void await(BooleanSupplier condition) throws Exception {
        for (int i = 0; i < 300; i++) { AtomicReference<Boolean> ready = new AtomicReference<>(false); onMain(() -> ready.set(condition.getAsBoolean())); if (ready.get()) return; Thread.sleep(50); }
        throw new AssertionError("Timed out: " + allText());
    }
    private void onMain(Runnable action) throws Exception {
        AtomicReference<Throwable> failure = new AtomicReference<>();
        host.runOnMainSync(() -> { try { action.run(); } catch (Throwable error) { failure.set(error); } });
        if (failure.get() != null) throw new Exception("Main-thread step failed", failure.get());
    }
}
