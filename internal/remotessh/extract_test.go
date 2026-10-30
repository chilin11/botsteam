package remotessh

import "testing"

func TestArchiveExpansionFitsPinnedLinuxPiAndStaysBounded(t *testing.T) {
	// Fixed Pi 1.4.0 linux-arm64 archive: native pi/pi=107260048 B;
	// complete archive expands to 114638019 B. These exceeded the old 100 MiB cap.
	if err := checkArchiveExpansion("pi/pi", 238, 107260048, 7377971); err != nil {
		t.Fatal(err)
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
