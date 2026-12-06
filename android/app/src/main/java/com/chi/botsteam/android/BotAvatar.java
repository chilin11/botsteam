package com.chi.botsteam.android;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RadialGradient;
import android.graphics.RectF;
import android.graphics.Shader;
import android.view.View;

import org.json.JSONObject;

import java.util.Locale;

/** Canvas port of the desktop persona avatars (web/appearance.js mountAvatar). */
final class BotAvatar extends View {
    /** light, mid, dark, face, accent; detail derived from the role key. */
    private static final Object[][] PERSONAS = {
            {"leader", 0xFFF4DFB3, 0xFFCFAD72, 0xFF8A6C43, 0xFF342F29, 0xFFE8CE96, "leader"},
            {"architect", 0xFFD6E3EF, 0xFF97B5CC, 0xFF57748E, 0xFF24323F, 0xFFBCDBEC, "architect"},
            {"backend_senior", 0xFFD1E6D9, 0xFF94B6A2, 0xFF527460, 0xFF25382E, 0xFFBEE4C9, "senior"},
            {"backend_junior", 0xFFD4E9E7, 0xFF91BDB7, 0xFF547F7B, 0xFF243A39, 0xFFBEE8DF, "junior"},
            {"frontend", 0xFFE5DEF2, 0xFFB4A1CF, 0xFF796791, 0xFF332B41, 0xFFDDD0F3, "frontend"},
            {"frontend_junior", 0xFFF2DFDC, 0xFFD0AAA4, 0xFF936C68, 0xFF41302F, 0xFFF0CBC2, "junior"},
            {"reviewer", 0xFFE0E4EB, 0xFFACB5C2, 0xFF717E91, 0xFF2E3542, 0xFFD5E0F2, "reviewer"},
            {"operator", 0xFFCDE9F6, 0xFF82B3D6, 0xFF3C6D94, 0xFF1F2D3A, 0xFF99D1F2, "operator"},
    };
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path path = new Path();
    private final RectF rect = new RectF();
    private int light, mid, darkColor, face, accent;
    private String detail;
    private Shader shell, visor;

    BotAvatar(Context context, String role) { super(context); setRole(role); setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); }

    void setRole(String role) {
        Object[] persona = PERSONAS[1];
        for (Object[] candidate : PERSONAS) if (candidate[0].equals(role)) persona = candidate;
        light = (int) persona[1]; mid = (int) persona[2]; darkColor = (int) persona[3]; face = (int) persona[4]; accent = (int) persona[5];
        detail = (String) persona[6]; shell = null; invalidate();
    }

    /** Identity color used for names/rules, like the desktop --bot-tint (mid on dark, dark on light). */
    static int tint(String role, boolean darkTheme) {
        for (Object[] candidate : PERSONAS) if (candidate[0].equals(role)) return (int) candidate[darkTheme ? 2 : 3];
        return (int) PERSONAS[1][darkTheme ? 2 : 3];
    }

    /** Same mapping as getBotRoleKey in web/app.js; unknown/custom fall back to the architect palette. */
    static String role(JSONObject employee) {
        if (employee == null) return "architect";
        String id = ChatState.string(employee, "id"), role = ChatState.string(employee, "role");
        String name = ChatState.string(employee, "name").toLowerCase(Locale.ROOT), level = ChatState.string(employee, "task_level");
        boolean junior = !level.isEmpty() ? level.equals("junior") : name.contains("初级") || name.contains("junior");
        if (role.equals("leader")) return "leader";
        switch (id) {
            case "bot_leader": return "leader";
            case "bot_architect": return "architect";
            case "bot_designer": return "frontend_junior";
            case "bot_backend_senior": return "backend_senior";
            case "bot_frontend": return "frontend";
            case "bot_tester": return "backend_junior";
            case "bot_reviewer": return "reviewer";
            default: break;
        }
        if (role.equals("architect") || role.equals("reviewer")) return role;
        if (role.equals("researcher")) return "architect";
        if (role.equals("designer")) return "frontend_junior";
        if (role.equals("qa")) return "backend_junior";
        if (role.equals("backend")) return junior ? "backend_junior" : "backend_senior";
        if (role.equals("frontend")) return junior ? "frontend_junior" : "frontend";
        return "architect";
    }

    @Override protected void onSizeChanged(int w, int h, int oldw, int oldh) { super.onSizeChanged(w, h, oldw, oldh); shell = null; }

    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        float size = Math.min(getWidth(), getHeight());
        if (size <= 0) return;
        canvas.save();
        canvas.translate((getWidth() - size) / 2f, (getHeight() - size) / 2f);
        canvas.scale(size / 64f, size / 64f);
        if (shell == null) {
            shell = new RadialGradient(22.8f, 20.85f, 38.4f, new int[]{light, mid, darkColor}, new float[]{0f, .56f, 1f}, Shader.TileMode.CLAMP);
            visor = new LinearGradient(0, 25, 0, 48, face, 0xFF171D23, Shader.TileMode.CLAMP);
        }
        fill(0x29080B10); rect.set(13, 55, 51, 61); canvas.drawOval(rect, paint);
        fill(darkColor); poly(canvas, 22, 53, 22, 48, 42, 48, 42, 53, 46, 56, 18, 56);
        round(canvas, 5, 27, 9, 16, 4.5f); round(canvas, 50, 27, 9, 16, 4.5f);
        stroke(mid, 3); line(canvas, 32, 17, 32, 9);
        fill(light); canvas.drawCircle(32, 8, 3, paint);
        paint.setStyle(Paint.Style.FILL); paint.setShader(shell); rect.set(9, 15, 55, 54); canvas.drawRoundRect(rect, 16, 16, paint); paint.setShader(null);
        stroke(0x73FFFFFF, 1.5f); path.reset(); path.moveTo(16, 24); path.cubicTo(18, 19, 23, 17, 30, 17); path.lineTo(38, 17); canvas.drawPath(path, paint);
        paint.setStyle(Paint.Style.FILL); paint.setShader(visor); rect.set(14, 25, 50, 48); canvas.drawRoundRect(rect, 10, 10, paint); paint.setShader(null);
        stroke(0x17FFFFFF, 2); path.reset(); path.moveTo(18, 30); path.cubicTo(23, 26, 39, 26, 46, 30); canvas.drawPath(path, paint);
        if (detail.equals("reviewer")) {
            stroke(accent, 1.3f); rect.set(18, 31, 30, 40); canvas.drawRoundRect(rect, 4, 4, paint); rect.set(34, 31, 46, 40); canvas.drawRoundRect(rect, 4, 4, paint);
            stroke(accent, 1.2f); line(canvas, 30, 35, 34, 35);
        }
        for (int cx : new int[]{24, 40}) {
            int cy = 34;
            if (detail.equals("junior")) { stroke(accent, 2.5f); path.reset(); path.moveTo(cx - 2, cy + 2); path.quadTo(cx, cy - 3, cx + 2, cy + 2); canvas.drawPath(path, paint); }
            else { fill(accent); rect.set(cx - 1.8f, cy - 2, cx + 1.8f, cy + 4); canvas.drawRoundRect(rect, 1.8f, 1.8f, paint); }
        }
        stroke((Math.round(255 * .85f) << 24) | (accent & 0xFFFFFF), 1.5f);
        if (detail.equals("senior")) line(canvas, 29, 43, 35, 43);
        else { path.reset(); path.moveTo(29, 42); path.quadTo(32, 45, 35, 42); canvas.drawPath(path, paint); }
        if (detail.equals("leader")) { stroke(darkColor, 1.5f); open(canvas, 26, 20, 29, 22, 32, 19, 35, 22, 38, 20); }
        if (detail.equals("architect")) { stroke(darkColor, 1.5f); open(canvas, 28, 21, 32, 18, 36, 21); }
        if (detail.equals("frontend")) { fill(light); canvas.drawCircle(42, 21, 2, paint); }
        if (detail.equals("operator")) { fill(accent); round(canvas, 26, 19, 12, 3, 1.5f); }
        canvas.restore();
    }
    private void fill(int color) { paint.setShader(null); paint.setStyle(Paint.Style.FILL); paint.setColor(color); }
    private void stroke(int color, float width) {
        paint.setShader(null); paint.setStyle(Paint.Style.STROKE); paint.setColor(color); paint.setStrokeWidth(width);
        paint.setStrokeCap(Paint.Cap.ROUND); paint.setStrokeJoin(Paint.Join.ROUND);
    }
    private void round(Canvas canvas, float x, float y, float w, float h, float r) { rect.set(x, y, x + w, y + h); canvas.drawRoundRect(rect, r, r, paint); }
    private void line(Canvas canvas, float x1, float y1, float x2, float y2) { canvas.drawLine(x1, y1, x2, y2, paint); }
    private void poly(Canvas canvas, float... points) { trace(points); path.close(); canvas.drawPath(path, paint); }
    private void open(Canvas canvas, float... points) { trace(points); canvas.drawPath(path, paint); }
    private void trace(float... points) {
        path.reset(); path.moveTo(points[0], points[1]);
        for (int i = 2; i < points.length; i += 2) path.lineTo(points[i], points[i + 1]);
    }
}
