package com.chi.botsteam.android;

import org.json.JSONObject;

import java.util.regex.Pattern;

/** A durable image_generated receipt (same acceptance rules as web/messages.js): this computer's file, never a provider URL. */
final class GeneratedImage {
    /** internal/imagegen.MaxImageBytes. */
    static final long MAX_BYTES = 20L << 20;
    private static final Pattern ID = Pattern.compile("image_[a-f0-9]{32}"), TASK = Pattern.compile("[A-Za-z0-9_-]+");
    private static final Pattern PATH = Pattern.compile("/api/tasks/[A-Za-z0-9_-]+/images/image_[a-f0-9]{32}");

    final String id, path, fileName, model;
    /** Pixels, or 0 when the receipt does not say. */
    final int width, height;

    private GeneratedImage(String id, String path, String fileName, String model, int width, int height) {
        this.id = id; this.path = path; this.fileName = fileName; this.model = model; this.width = width; this.height = height;
    }
    /** Null unless the receipt belongs to this event's task and Run and names exactly its own file. */
    static GeneratedImage from(JSONObject data, String task, String run) {
        String id = ChatState.string(data, "id"), path = ChatState.string(data, "url"), file = ChatState.string(data, "file_name"), model = ChatState.string(data, "model_id");
        if (!ID.matcher(id).matches() || !TASK.matcher(task).matches() || !task.equals(ChatState.string(data, "task_id")) || run.isEmpty() || !run.equals(ChatState.string(data, "run_id"))
                || !path.equals("/api/tasks/" + task + "/images/" + id) || model.isEmpty() || ChatState.string(data, "provider_id").isEmpty()) return null;
        switch (ChatState.string(data, "mime_type")) { case "image/png": case "image/jpeg": case "image/webp": break; default: return null; }
        if (!file.equals(id + ".png") && !file.equals(id + ".jpg") && !file.equals(id + ".jpeg") && !file.equals(id + ".webp")) return null;
        return new GeneratedImage(id, path, file, model, Math.max(0, data.optInt("width")), Math.max(0, data.optInt("height")));
    }
    /** The original's download address, or null for anything that is not a generated image path. */
    static String download(String path) { return path != null && PATH.matcher(path).matches() ? path + "?download=1" : null; }

    /** {width, height} of the thumbnail inside a box, so the row keeps its height before the picture arrives. */
    int[] fit(int maxWidth, int maxHeight) {
        if (width == 0 || height == 0) return new int[]{maxWidth, Math.min(maxHeight, maxWidth * 3 / 4)};
        double scale = Math.min((double) maxWidth / width, (double) maxHeight / height);
        return new int[]{Math.max(maxWidth / 5, (int) Math.round(width * scale)), Math.max(maxHeight / 5, (int) Math.round(height * scale))};
    }
    /** Power-of-two decode step that keeps both sides within limit pixels. */
    static int sample(int width, int height, int limit) {
        int step = 1;
        while (Math.max(width, height) / step > limit) step *= 2;
        return step;
    }
}
