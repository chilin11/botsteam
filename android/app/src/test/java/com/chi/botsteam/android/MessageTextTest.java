package com.chi.botsteam.android;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class MessageTextTest {
    private static int sum(int[] values) { int out = 0; for (int value : values) out += value; return out; }

    @Test public void tableThatFitsKeepsNaturalWidths() {
        assertArrayEquals(new int[]{80, 120}, MessageText.fitColumns(new int[]{80, 120}, 400, 72));
    }

    @Test public void narrowColumnsKeepTheirWidthAndWideOnesShareTheRest() {
        int[] width = MessageText.fitColumns(new int[]{90, 600, 60, 700}, 1000, 72);
        assertEquals(90, width[0]); assertEquals(60, width[2]);
        assertEquals(425, width[1]); assertEquals(425, width[3]);
        assertEquals(1000, sum(width));
    }

    @Test public void tooManyColumnsScrollAtNaturalWidth() {
        int[] natural = {200, 200, 200, 200, 200, 200};
        assertArrayEquals(natural, MessageText.fitColumns(natural, 360, 72));
    }

    @Test public void unknownWidthKeepsNaturalWidths() {
        assertArrayEquals(new int[]{500, 500}, MessageText.fitColumns(new int[]{500, 500}, -1, 72));
    }
}
