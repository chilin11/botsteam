package com.chi.botsteam.android;

import java.math.BigDecimal;
import java.math.RoundingMode;

/** Pure number/duration formatting for task cards. Never invents a value: callers pass real data. */
final class Formats {
    private Formats() {}

    /**
     * Token counts in decimal K/M/B for every language, the same as the desktop app: at most two
     * decimals, trailing zeros trimmed; rounding that reaches the next unit is promoted (999,999 → 1M).
     */
    static String tokens(long value) {
        if (value < 0) return "";
        if (value < 1_000) return Long.toString(value);
        long[] units = {1_000L, 1_000_000L, 1_000_000_000L};
        String[] names = {"K", "M", "B"};
        for (int i = 0; i < units.length; i++) {
            String scaled = scaled(value, units[i], 2);
            if (i == units.length - 1 || new BigDecimal(scaled).compareTo(BigDecimal.valueOf(1_000)) < 0) return scaled + names[i];
        }
        return Long.toString(value);
    }

    private static String scaled(long value, long unit, int decimals) {
        BigDecimal result = BigDecimal.valueOf(value).divide(BigDecimal.valueOf(unit), decimals, RoundingMode.HALF_UP).stripTrailingZeros();
        return result.scale() < 0 ? result.setScale(0, RoundingMode.UNNECESSARY).toPlainString() : result.toPlainString();
    }

    /** Exact count with thousands separators (2,723,128), for the detail view where nothing is rounded. */
    static String exact(long value) {
        if (value < 0) return "";
        String digits = Long.toString(value);
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < digits.length(); i++) {
            if (i > 0 && (digits.length() - i) % 3 == 0) out.append(',');
            out.append(digits.charAt(i));
        }
        return out.toString();
    }

    /** Elapsed seconds: zh "1小时31分钟" / "48分钟8秒" / "12秒"; en "1h 31m" / "48m 8s" / "12s". */
    static String duration(long seconds, boolean zh) {
        if (seconds < 0) return "";
        long hours = seconds / 3600, minutes = seconds % 3600 / 60, rest = seconds % 60;
        StringBuilder out = new StringBuilder();
        if (hours > 0) {
            out.append(hours).append(zh ? "小时" : "h");
            if (minutes > 0) out.append(zh ? "" : " ").append(minutes).append(zh ? "分钟" : "m");
        } else if (minutes > 0) {
            out.append(minutes).append(zh ? "分钟" : "m");
            if (rest > 0) out.append(zh ? "" : " ").append(rest).append(zh ? "秒" : "s");
        } else out.append(rest).append(zh ? "秒" : "s");
        return out.toString();
    }
}
