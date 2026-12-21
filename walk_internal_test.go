package libxfat

import (
	"fmt"
	"testing"
)

// TestStopOnReadErrorRefusesOnlyLiveOmissions pins which omissions a strict walk
// refuses. The default depth ceiling needs maxWalkDepth+1 nested directories to
// reach, far more than an in-memory fixture should build, so the depth rows are
// tested here against the decision itself; the image tests in tests/ cover every
// other reason end to end.
func TestStopOnReadErrorRefusesOnlyLiveOmissions(t *testing.T) {
	live := Entry{etype: EXFAT_DIRRECORD_FILEDIR}
	deleted := Entry{etype: EXFAT_DIRRECORD_DEL_FILEDIR}
	if live.IsDeleted() || !deleted.IsDeleted() {
		t.Fatalf("fixture entries: live.IsDeleted()=%v deleted.IsDeleted()=%v", live.IsDeleted(), deleted.IsDeleted())
	}

	for _, tc := range []struct {
		maxDepth int
		entry    Entry
		reason   SkipReason
		want     bool
	}{
		// The depth cap is refused only when it is the library's ceiling: a
		// MaxDepth of 0 selects it, and one above it is clamped to it.
		{0, live, SkipDepthLimit, true},
		{1, live, SkipDepthLimit, false},
		{maxWalkDepth, live, SkipDepthLimit, false},
		{maxWalkDepth + 1, live, SkipDepthLimit, true},
		{0, deleted, SkipDepthLimit, false},

		{0, live, SkipReadError, true},
		{0, deleted, SkipReadError, true},
		{0, live, SkipInvalidCluster, true},
		{0, deleted, SkipInvalidCluster, false},
		{0, live, SkipPartialRead, true},
		{0, deleted, SkipPartialRead, false},
		{0, live, SkipEntrySetDropped, true},

		{0, live, SkipRevisit, false},
		{0, deleted, SkipDeletedUnrecoverable, false},
	} {
		state := "live"
		if tc.entry.IsDeleted() {
			state = "deleted"
		}
		t.Run(fmt.Sprintf("%s/%s/MaxDepth=%d", tc.reason, state, tc.maxDepth), func(t *testing.T) {
			strict := &treeWalk{opts: WalkOptions{StopOnReadError: true, MaxDepth: tc.maxDepth}}
			if got := strict.refuses(tc.entry, tc.reason); got != tc.want {
				t.Errorf("refuses() = %v, want %v", got, tc.want)
			}
			lenient := &treeWalk{opts: WalkOptions{MaxDepth: tc.maxDepth}}
			if lenient.refuses(tc.entry, tc.reason) {
				t.Error("refuses() = true without StopOnReadError")
			}
		})
	}
}
