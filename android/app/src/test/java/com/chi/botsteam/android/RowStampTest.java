package com.chi.botsteam.android;

import static org.junit.Assert.*;

import org.junit.Test;

import java.util.Arrays;

public final class RowStampTest {
    @Test public void onlyADifferenceRedraws() {
        RowStamp stamp = new RowStamp();
        assertTrue("never drawn", stamp.changed("a", null, 1)); assertFalse(stamp.changed(new String("a"), null, 1));
        assertTrue(stamp.changed("a", "", 1)); assertTrue(stamp.changed(Arrays.asList("x"))); assertFalse(stamp.changed(Arrays.asList(new String("x")))); assertTrue(stamp.changed(Arrays.asList("x", "y")));
    }
}
