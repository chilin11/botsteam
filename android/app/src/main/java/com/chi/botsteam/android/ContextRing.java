package com.chi.botsteam.android;

/** Small progress ring for the context chip (desktop conic ring). */
final class ContextRing extends android.graphics.drawable.Drawable {
    private final android.graphics.Paint track = new android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG), arc = new android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG);
    private final android.graphics.RectF box = new android.graphics.RectF();
    private int percent = -1;
    ContextRing(int trackColor, float stroke) {
        for (android.graphics.Paint paint : new android.graphics.Paint[]{track, arc}) { paint.setStyle(android.graphics.Paint.Style.STROKE); paint.setStrokeWidth(stroke); paint.setStrokeCap(android.graphics.Paint.Cap.ROUND); }
        track.setColor(trackColor);
    }
    void set(int value, int color) { percent = value; arc.setColor(color); invalidateSelf(); }
    @Override public void draw(android.graphics.Canvas canvas) {
        float inset = track.getStrokeWidth() / 2 + 1; box.set(getBounds()); box.inset(inset, inset);
        canvas.drawOval(box, track); if (percent > 0) canvas.drawArc(box, -90, percent * 3.6f, false, arc);
    }
    @Override public void setAlpha(int alpha) {}
    @Override public void setColorFilter(android.graphics.ColorFilter filter) {}
    @Override public int getOpacity() { return android.graphics.PixelFormat.TRANSLUCENT; }
}
