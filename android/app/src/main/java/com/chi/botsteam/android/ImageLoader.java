package com.chi.botsteam.android;

import android.app.Dialog;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.util.LruCache;
import android.view.Gravity;
import android.view.View;
import android.view.ViewTreeObserver;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.util.List;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;

/**
 * Pictures from the signed-in computer: thumbnails in the chat and the full-size sheet. The original
 * goes through an app-private temporary file and is decoded at a bounded size, so neither its bytes
 * nor its pixels are ever held whole in memory. One at a time, on its own thread.
 */
final class ImageLoader {
    interface Host {
        NativeUi ui();
        boolean zh();
        ApiClient api();
        void run(ExecutorService executor, Callable<Bitmap> work, Consumer<Bitmap> done, Consumer<Exception> failed);
        void save(GeneratedImage image);
    }
    private static final ExecutorService EXECUTOR = Executors.newSingleThreadExecutor(work -> { Thread thread = new Thread(work, "BotsTeam-images"); thread.setDaemon(true); return thread; });
    private static final int FULL_PIXELS = 2048, THUMB_PIXELS = 900;

    private final Host host;
    private final LruCache<String, Bitmap> thumbs = new LruCache<String, Bitmap>(12 << 20) {
        @Override protected int sizeOf(String key, Bitmap value) { return value.getByteCount(); }
    };
    ImageLoader(Host host) { this.host = host; }
    void clear() { thumbs.evictAll(); }

    private static Bitmap read(ApiClient client, File directory, String path, long limit, int pixels, BooleanSupplier cancelled) throws IOException {
        if (cancelled.getAsBoolean()) throw new IOException("no longer shown");
        File file = File.createTempFile("image", null, directory);
        try {
            try (FileOutputStream out = new FileOutputStream(file)) { client.download(path, out, limit, null); }
            BitmapFactory.Options options = new BitmapFactory.Options(); options.inJustDecodeBounds = true;
            BitmapFactory.decodeFile(file.getPath(), options);
            if (options.outWidth <= 0 || options.outHeight <= 0) throw new IOException("undecodable");
            options.inJustDecodeBounds = false; options.inSampleSize = GeneratedImage.sample(options.outWidth, options.outHeight, pixels);
            Bitmap bitmap = BitmapFactory.decodeFile(file.getPath(), options);
            if (bitmap == null) throw new IOException("undecodable");
            return bitmap;
        } catch (OutOfMemoryError tooLarge) { throw new IOException("too large to show"); }
        finally { if (!file.delete()) file.deleteOnExit(); }
    }

    /** The picture in a tall sheet with one way to keep the original. */
    void open(String title, String path, long limit, Runnable save) {
        ApiClient client = host.api(); if (client == null) return;
        NativeUi ui = host.ui(); boolean zh = host.zh();
        LinearLayout content = ui.column(0); content.setPadding(ui.dp(16), ui.dp(4), ui.dp(16), ui.dp(16));
        TextView state = ui.text(zh ? "正在读取图片…" : "Loading image…", 14, ui.dim); content.addView(state);
        Dialog sheet = ui.sheet(title, content, true); sheet.show();
        File directory = ui.context.getCacheDir();
        host.run(EXECUTOR, () -> read(client, directory, path, limit, FULL_PIXELS, () -> !sheet.isShowing()), bitmap -> {
            if (!sheet.isShowing()) return;
            ImageView image = new ImageView(ui.context); image.setImageBitmap(bitmap); image.setAdjustViewBounds(true); image.setContentDescription(title);
            content.removeAllViews(); content.addView(image, new LinearLayout.LayoutParams(-1, -2));
            TextView keep = ui.button(zh ? "保存到手机" : "Save to phone", NativeUi.Kind.SUBTLE, () -> { sheet.dismiss(); save.run(); });
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2); params.topMargin = ui.dp(12); content.addView(keep, params);
        }, error -> { if (sheet.isShowing()) state.setText(zh ? "图片无法读取或已不在此项目中。" : "The image could not be read or is no longer in this project."); });
    }

    /** Shows the images of one reply; views stay while the list is the same. */
    void bind(LinearLayout holder, List<GeneratedImage> images) {
        StringBuilder stamp = new StringBuilder(); for (GeneratedImage image : images) stamp.append(image.id).append('|');
        if (stamp.toString().equals(holder.getTag())) return;
        holder.setTag(stamp.toString()); holder.removeAllViews(); holder.setVisibility(images.isEmpty() ? View.GONE : View.VISIBLE);
        NativeUi ui = host.ui();
        for (GeneratedImage image : images) {
            int[] size = image.fit(ui.dp(260), ui.dp(300));
            LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(size[0], size[1]); params.setMargins(0, ui.dp(6), 0, ui.dp(4));
            holder.addView(new Thumb(ui, image), params);
            TextView caption = ui.single((host.zh() ? "生成图片 · " : "Generated image · ") + image.model + (image.width > 0 && image.height > 0 ? " · " + image.width + "×" + image.height : ""), 11.5f, ui.dim);
            caption.setPadding(0, 0, 0, ui.dp(6)); holder.addView(caption);
        }
    }

    /** Reads its picture only once it is actually on screen; a long history of images costs nothing. */
    @android.annotation.SuppressLint("ViewConstructor")
    private final class Thumb extends FrameLayout implements ViewTreeObserver.OnPreDrawListener {
        private final GeneratedImage image;
        private final TextView state;
        private final android.graphics.Rect visible = new android.graphics.Rect();
        private volatile boolean attached;
        private boolean waiting, reading, shown, failed;

        Thumb(NativeUi ui, GeneratedImage image) {
            super(ui.context); this.image = image;
            state = ui.text("", 12.5f, ui.dim); state.setGravity(Gravity.CENTER); addView(state, new LayoutParams(-1, -1));
            ui.press(this, ui.dark ? ui.outline(ui.cardSubtle, ui.borderSubtle, 16) : ui.shape(ui.cardSubtle, 16), 16); setClipToOutline(true);
            setContentDescription(host.zh() ? "生成图片，点按查看" : "Generated image, tap to view");
            setOnClickListener(view -> {
                if (failed) { load(); return; }
                open(host.zh() ? "生成图片" : "Generated image", image.path, GeneratedImage.MAX_BYTES, () -> host.save(image));
            });
            ApiClient client = host.api(); Bitmap kept = client == null ? null : thumbs.get(client.origin() + image.path);
            if (kept != null) show(kept);
        }
        private void show(Bitmap bitmap) {
            shown = true; removeAllViews();
            ImageView picture = new ImageView(getContext()); picture.setScaleType(ImageView.ScaleType.CENTER_CROP); picture.setImageBitmap(bitmap);
            picture.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO); addView(picture, new LayoutParams(-1, -1));
        }
        private void watch(boolean on) {
            if (waiting == on) return;
            waiting = on;
            if (on) getViewTreeObserver().addOnPreDrawListener(this); else getViewTreeObserver().removeOnPreDrawListener(this);
        }
        @Override protected void onAttachedToWindow() { super.onAttachedToWindow(); attached = true; if (!shown && !reading) watch(true); }
        @Override protected void onDetachedFromWindow() { watch(false); attached = false; super.onDetachedFromWindow(); }
        @Override public boolean onPreDraw() {
            if (getGlobalVisibleRect(visible)) { watch(false); load(); }
            return true;
        }
        private void load() {
            ApiClient client = host.api(); if (client == null || shown || reading) return;
            reading = true; failed = false; state.setText(host.zh() ? "正在读取图片…" : "Loading image…");
            File directory = getContext().getCacheDir(); String key = client.origin() + image.path;
            host.run(EXECUTOR, () -> read(client, directory, image.path, GeneratedImage.MAX_BYTES, THUMB_PIXELS, () -> !attached), bitmap -> {
                reading = false; thumbs.put(key, bitmap); show(bitmap);
            }, error -> {
                reading = false; failed = attached;
                state.setText(!attached ? "" : host.zh() ? "图片未能读取 · 点按重试" : "Couldn’t load the image · Tap to retry");
            });
        }
    }
}
