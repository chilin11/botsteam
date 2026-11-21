package remotessh

import "testing"

func TestArchiveExpansionFitsPinnedLinuxPiAndStaysBounded(t *testing.T) {
	// Fixed Pi 1.4.0 linux-arm64 archive: native pi/pi=107260048 B;
	// complete archive expands to 114638019 B. These exceeded the old 100 MiB cap.
	// Pinned Pi 1.5.2 linux-x64 (the largest Linux asset): pi/pi=122902704 B of
	// 130446465 B in 234 entries, still inside the 128 MiB per-file cap.
	for _, tc := range []struct {
		count       int
		size, other int64
	}{{238, 107260048, 7377971}, {234, 122902704, 7543761}} {
		if err := checkArchiveExpansion("pi/pi", tc.count, tc.size, tc.other); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		count       int
		size, total int64
	}{
		{1, maxExtractFile + 1, 0}, {20001, 1, 0}, {1, -1, 0}, {2, 10, maxExtracted - 9},
	} {
		if err := checkArchiveExpansion("pi/entry", tc.count, tc.size, tc.total); err == nil {
			t.Fatalf("accepted over-limit %+v", tc)
		}
	}
}
