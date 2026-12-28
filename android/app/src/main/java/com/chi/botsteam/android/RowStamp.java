package com.chi.botsteam.android;

import java.util.Arrays;

/** What one transcript row was last drawn from. An unchanged row is left alone: no text is set and nothing is laid out again. */
final class RowStamp {
    private Object[] drawn;
    boolean changed(Object... values) {
        if (Arrays.equals(values, drawn)) return false;
        drawn = values.clone(); return true;
    }
}
