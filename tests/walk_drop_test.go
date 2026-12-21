package test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/aoiflux/libxfat"
)

// Clusters used only by the drop image, clear of the superfloppy's own (2-30), the
// skip image's (60-70) and the truncated image's (510-513).
const (
	dropDirCluster  = 80 // /drops: one live directory holding a set for each way a set can die
	dropFullCluster = 82 // /full: one cluster of sets with no end-of-directory record

	// dropHugeLength is a DataLength no cluster heap in these fixtures can hold.
	dropHugeLength = 1 << 32
)

// heapCluster returns the bytes of cluster in an image laid out like the
// superfloppy fixture.
func heapCluster(image []byte, cluster uint32) []byte {
	start := sfHeapOffsetSector*sfSectorSize + int(cluster-2)*sfClusterSize
	return image[start : start+sfClusterSize]
}

// heapClusterStart is where cluster begins in such an image.
func heapClusterStart(cluster uint32) int {
	return sfHeapOffsetSector*sfSectorSize + int(cluster-2)*sfClusterSize
}

// setFatEntry links cluster to next in the image's only FAT.
func setFatEntry(image []byte, cluster, next uint32) {
	fat := image[sfFatOffsetSector*sfSectorSize : (sfFatOffsetSector+sfFatSizeSectors)*sfSectorSize]
	binary.LittleEndian.PutUint32(fat[cluster*4:cluster*4+4], next)
}

// markClusterAllocated sets cluster's bit in the superfloppy's allocation bitmap.
func markClusterAllocated(image []byte, cluster uint32) {
	bitmap := heapCluster(image, sfBitmapCluster)
	index := cluster - 2
	bitmap[index/8] |= 1 << (index % 8)
}

// dirWriter lays entry sets into one directory cluster in order and remembers the
// slot each set's primary record landed in.
type dirWriter struct {
	t      testing.TB
	dir    []byte
	offset int
}

// newRootWriter starts after the root's last record, as buildDamagedImage does.
func newRootWriter(t testing.TB, image []byte) *dirWriter {
	root := heapCluster(image, sfRootCluster)
	offset := 0
	for offset < len(root) && root[offset] != 0x00 {
		offset += 32
	}
	return &dirWriter{t: t, dir: root, offset: offset}
}

func (w *dirWriter) add(records []byte) uint32 {
	w.t.Helper()
	if w.offset+len(records) > len(w.dir) {
		w.t.Fatalf("directory overflows its cluster at slot %d", w.offset/32)
	}
	slot := uint32(w.offset / 32)
	copy(w.dir[w.offset:], records)
	w.offset += len(records)
	return slot
}

// wantDrop is one entry set a walk must report as SkipEntrySetDropped.
type wantDrop struct {
	dir     string // the containing directory's walk path
	cluster uint32 // its first cluster, which the dropped entry names as its parent
	slot    uint32 // the slot of the set's primary record
	name    string // the name as far as it was assembled
	why     string // a substring of the cause
}

// buildDropImage returns the superfloppy volume with a set for every way the
// parser used to lose a live entry set without a word, each followed by
// something the walk must still deliver:
//
//	/rootbad.bin             stream extension names a cluster past the heap
//	/drops                   cluster 80
//	/drops/good-1.txt
//	/drops/badstream.bin     stream extension names a cluster past the heap
//	/drops/hugelen.bin       stream extension claims more bytes than the heap has
//	/drops/<sc0>             SecondaryCount 0
//	/drops/<sc19>            SecondaryCount 19, one more than the specification allows
//	/drops/cut.txt           SecondaryCount one too many, so the next set cuts it off
//	/drops/mixed.txt         its name record carries the deleted type, 0x41
//	/drops/badsum.bin        its checksum is wrong (dropped only under RejectChecksumMismatch)
//	/drops/vendor.bin        carries a Vendor Extension secondary - valid, and must be delivered
//	/drops/good-2.txt
//	/drops/endcut.txt        SecondaryCount one too many, so the end-of-directory record cuts it off
//	/full                    cluster 82, full of sets; the last one's SecondaryCount runs past the data
//	/after.txt
//
// The wanted drops come back in the order a walk reports them: the root's before
// any root entry, then each directory's after its own callback.
func buildDropImage(t *testing.T) ([]byte, []wantDrop) {
	t.Helper()

	image := buildSuperfloppyImage()
	for _, cluster := range []uint32{dropDirCluster, dropFullCluster} {
		setFatEntry(image, cluster, 0xffffffff)
		markClusterAllocated(image, cluster)
	}

	var want []wantDrop
	drop := func(dir string, cluster, slot uint32, name, why string) {
		want = append(want, wantDrop{dir: dir, cluster: cluster, slot: slot, name: name, why: why})
	}

	root := newRootWriter(t, image)
	slot := root.add(sfBuildEntrySet(sfEntrySet{name: "rootbad.bin", attrs: 0x20, cluster: skFar, size: 4}))
	drop("/", sfRootCluster, slot, "rootbad.bin", "FirstCluster")
	root.add(sfBuildEntrySet(sfEntrySet{name: "drops", attrs: 0x10, cluster: dropDirCluster, size: sfClusterSize}))
	root.add(sfBuildEntrySet(sfEntrySet{name: "full", attrs: 0x10, cluster: dropFullCluster, size: sfClusterSize}))
	root.add(sfBuildEntrySet(sfEntrySet{name: "after.txt", attrs: 0x20}))

	drops := &dirWriter{t: t, dir: heapCluster(image, dropDirCluster)}
	inDrops := func(slot uint32, name, why string) { drop("/drops", dropDirCluster, slot, name, why) }

	drops.add(sfBuildEntrySet(sfEntrySet{name: "good-1.txt", attrs: 0x20}))

	slot = drops.add(sfBuildEntrySet(sfEntrySet{name: "badstream.bin", attrs: 0x20, cluster: skFar, size: 4}))
	inDrops(slot, "badstream.bin", "FirstCluster")

	slot = drops.add(sfBuildEntrySet(sfEntrySet{name: "hugelen.bin", attrs: 0x20, cluster: 81, size: dropHugeLength}))
	inDrops(slot, "hugelen.bin", "DataLength")

	// A refused primary is reported before any of its records are read, so it has
	// no name to give. Its own secondaries follow it as strays.
	withCount := func(name string, count byte) []byte {
		set := sfBuildEntrySet(sfEntrySet{name: name, attrs: 0x20})
		set[1] = count
		return set
	}
	slot = drops.add(withCount("sc0.txt", 0))
	inDrops(slot, "", "SecondaryCount 0")
	slot = drops.add(withCount("sc19.txt", 19))
	inDrops(slot, "", "SecondaryCount 19")

	// One secondary more than the set holds, so the set is still open when the
	// next primary arrives.
	slot = drops.add(withCount("cut.txt", 3))
	inDrops(slot, "cut.txt", "cut off")

	// A deleted name record inside a live set. Type validation masks the in-use
	// bit, so without the allocation check this would splice a deleted name onto a
	// live file; with it, the set can never complete.
	mixed := sfBuildEntrySet(sfEntrySet{name: "mixed.txt", attrs: 0x20})
	mixed[64] = 0x41
	slot = drops.add(mixed)
	inDrops(slot, "", "allocation state")

	badsum := sfBuildEntrySet(sfEntrySet{name: "badsum.bin", attrs: 0x20})
	badsum[2] ^= 0xff
	drops.add(badsum)

	drops.add(sfBuildEntrySet(sfEntrySet{name: "vendor.bin", attrs: 0x20, vendorSecondaries: 1}))
	drops.add(sfBuildEntrySet(sfEntrySet{name: "good-2.txt", attrs: 0x20}))

	slot = drops.add(withCount("endcut.txt", 3))
	inDrops(slot, "endcut.txt", "end-of-directory")

	// /full is a single cluster with no end-of-directory record, which is legal:
	// the directory simply ends where its data does. Its last set claims one
	// secondary more than it has, so the data ends with the set still open.
	full := heapCluster(image, dropFullCluster)
	fillDirCluster(full, false)
	last := (fillDirClusterSets - 1) * 4 * 32
	full[last+1]++
	drop("/full", dropFullCluster, uint32(last/32), fillDirClusterName(fillDirClusterSets-1), "end of the directory's data")

	return image, want
}

// dropImagePaths is what a default walk of the drop image delivers.
func dropImagePaths() []string {
	paths := []string{
		"/$BitMap",
		"/$UpCase",
		"/readme.txt",
		"/" + sfLongName,
		"/" + sfUnicodeName,
		"/docs",
		"/docs/nested",
		"/docs/nested/deep.bin",
		"/docs/notes.txt",
		"/docs/" + sfUnnamedDirName,
		"/docs/" + sfUnnamedDirName + "/buried.txt",
		"/unwritten.bin",
		"/threerun.bin",
		"/descending.bin",
		"/fragmented.bin",
		"/drops",
		"/drops/good-1.txt",
		"/drops/badsum.bin",
		"/drops/vendor.bin",
		"/drops/good-2.txt",
		"/full",
	}
	for i := 0; i < fillDirClusterSets-1; i++ {
		paths = append(paths, "/full/"+fillDirClusterName(i))
	}
	return append(paths, "/after.txt", "/$MBR", "/$FAT1", "/$OrphanFiles")
}

func openDropImage(t *testing.T, image []byte, rejectChecksumMismatch bool) *libxfat.ExFAT {
	t.Helper()

	fs, err := libxfat.Open(libxfat.Source{
		Reader:                 bytes.NewReader(image),
		Size:                   int64(len(image)),
		Strict:                 true,
		IgnorePartitionOffset:  true,
		RejectChecksumMismatch: rejectChecksumMismatch,
	})
	if err != nil {
		t.Fatalf("open the drop image: %v", err)
	}
	return fs
}

func droppedSkips(skips []skipRecord) []skipRecord {
	var out []skipRecord
	for _, s := range skips {
		if s.reason == libxfat.SkipEntrySetDropped {
			out = append(out, s)
		}
	}
	return out
}

func checkDrop(t *testing.T, got skipRecord, want wantDrop) {
	t.Helper()

	if got.path != want.dir {
		t.Errorf("drop at slot %d: path %q, want the containing directory %q", want.slot, got.path, want.dir)
	}
	if slot := got.entry.EntrySlotIndex(); slot != want.slot {
		t.Errorf("%s: dropped set at slot %d, want %d", want.dir, slot, want.slot)
	}
	if parent := got.entry.ParentFirstCluster(); parent != want.cluster {
		t.Errorf("%s slot %d: parent cluster %d, want %d", want.dir, want.slot, parent, want.cluster)
	}
	if _, ok := got.entry.EntrySetOffset(); !ok {
		t.Errorf("%s slot %d: the dropped set carries no entry-set offset", want.dir, want.slot)
	}
	if name := got.entry.Name(); name != want.name {
		t.Errorf("%s slot %d: name %q, want %q", want.dir, want.slot, name, want.name)
	}
	if !errors.Is(got.err, libxfat.ErrEntrySetDropped) {
		t.Errorf("%s slot %d: error %v does not wrap ErrEntrySetDropped", want.dir, want.slot, got.err)
	} else if !strings.Contains(got.err.Error(), want.why) {
		t.Errorf("%s slot %d: error %q does not say %q", want.dir, want.slot, got.err, want.why)
	}
}

// TestWalkReportsDroppedEntrySets is XFAT-1 and XFAT-3. Every live set the parser
// could not assemble used to vanish: neither the walk callback nor OnSkip heard of
// it, and the walk returned nil, so a change-detection pass comparing two states
// of the volume read each one as a deleted file.
func TestWalkReportsDroppedEntrySets(t *testing.T) {
	image, want := buildDropImage(t)
	fs := openDropImage(t, image, false)

	records, skips := collectWalkAndSkips(t, fs, libxfat.WalkOptions{})

	if got := walkPaths(records); !slices.Equal(got, dropImagePaths()) {
		t.Errorf("walk delivered\n got %q\nwant %q", got, dropImagePaths())
	}

	dropped := droppedSkips(skips)
	if len(dropped) != len(skips) {
		t.Errorf("skips other than dropped sets were reported: %q", skipPaths(skips))
	}
	if len(dropped) != len(want) {
		t.Fatalf("got %d dropped sets, want %d; skips %q", len(dropped), len(want), skipPaths(skips))
	}
	for i := range want {
		checkDrop(t, dropped[i], want[i])
	}
}

// TestWalkReportsChecksumRejectedSet covers the opt-in drop. A caller who sets
// RejectChecksumMismatch asked for such sets to be withheld, but withholding one
// in silence makes it look as if the file were never there.
func TestWalkReportsChecksumRejectedSet(t *testing.T) {
	image, _ := buildDropImage(t)

	records, skips := collectWalkAndSkips(t, openDropImage(t, image, true), libxfat.WalkOptions{})
	if slices.Contains(walkPaths(records), "/drops/badsum.bin") {
		t.Errorf("RejectChecksumMismatch delivered the mismatched set")
	}

	var found bool
	for _, s := range droppedSkips(skips) {
		if s.entry.Name() != "badsum.bin" {
			continue
		}
		found = true
		if s.path != "/drops" {
			t.Errorf("badsum.bin reported under %q, want /drops", s.path)
		}
		if !errors.Is(s.err, libxfat.ErrEntrySetDropped) || !errors.Is(s.err, libxfat.ErrNameChecksumMismatch) {
			t.Errorf("badsum.bin error %v, want one wrapping both ErrEntrySetDropped and ErrNameChecksumMismatch", s.err)
		}
	}
	if !found {
		t.Fatalf("the rejected badsum.bin was not reported; skips %q", skipPaths(skips))
	}

	// Without the option the mismatch is recorded on the entry and nothing is
	// withheld, so nothing is reported for it.
	records, skips = collectWalkAndSkips(t, openDropImage(t, image, false), libxfat.WalkOptions{})
	for _, r := range records {
		if r.path == "/drops/badsum.bin" && !r.entry.NameChecksumMismatch() {
			t.Errorf("badsum.bin was delivered without its checksum mismatch recorded")
		}
	}
	for _, s := range droppedSkips(skips) {
		if s.entry.Name() == "badsum.bin" {
			t.Errorf("badsum.bin was reported dropped without RejectChecksumMismatch")
		}
	}
}

// TestWalkDeliversVendorSecondarySets is XFAT-4. A Vendor Extension record is a
// benign secondary that a set's SecondaryCount and checksum both cover. The
// parser counted down only for the stream and name records, so the set never
// finished and the file was lost on a perfectly valid volume.
func TestWalkDeliversVendorSecondarySets(t *testing.T) {
	image, _ := buildDropImage(t)

	for _, r := range walkAll(t, openDropImage(t, image, false), libxfat.WalkOptions{}) {
		if r.path != "/drops/vendor.bin" {
			continue
		}
		if !r.entry.NameChecksumVerified() {
			t.Errorf("vendor.bin delivered, but its checksum did not verify: %v", r.entry.NameChecksumError())
		}
		return
	}
	t.Fatalf("/drops/vendor.bin was not delivered")
}

// TestWalkOnSkipErrorStopsAtADroppedSet: the root's dropped set is reported before
// any root entry, so an OnSkip that refuses it ends the walk before the callback
// has been handed anything.
func TestWalkOnSkipErrorStopsAtADroppedSet(t *testing.T) {
	image, _ := buildDropImage(t)
	fs := openDropImage(t, image, false)

	sentinel := errors.New("refuse the first dropped set")
	calls, delivered := 0, 0
	err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
		OnSkip: func(path string, _ libxfat.Entry, reason libxfat.SkipReason, _ error) error {
			calls++
			if reason != libxfat.SkipEntrySetDropped || path != "/" {
				t.Errorf("first skip %s %q, want the root's dropped set", reason, path)
			}
			return sentinel
		},
	}, func(string, uint32, libxfat.Entry) error {
		delivered++
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WalkWithOptions = %v, want OnSkip's own error", err)
	}
	if calls != 1 || delivered != 0 {
		t.Errorf("OnSkip ran %d times and the callback %d; want 1 and 0", calls, delivered)
	}
}

// TestWalkHealthyVolumeHasNoSkips guards the other side of every fix here: a
// volume a formatter could have written produces no skip of any kind, and a
// strict walk of it succeeds.
func TestWalkHealthyVolumeHasNoSkips(t *testing.T) {
	fs := openSuperfloppy(t, true)

	for _, opts := range []libxfat.WalkOptions{
		{},
		{StopOnReadError: true},
		{IncludeDeleted: true, DescendDeletedDirectories: true, StopOnReadError: true},
	} {
		_, skips := collectWalkAndSkips(t, fs, opts)
		if len(skips) != 0 {
			t.Errorf("%+v: a healthy volume reported skips %q", opts, skipPaths(skips))
		}
	}
}

// findSet returns the records of the entry set in dir whose name is name, so a
// test can damage one set of a fixture it did not build.
func findSet(t *testing.T, dir []byte, name string) []byte {
	t.Helper()

	for offset := 0; offset+32 <= len(dir); offset += 32 {
		if dir[offset]&0x7f != libxfat.EXFAT_DIRRECORD_DEL_FILEDIR {
			continue
		}
		end := offset + (1+int(dir[offset+1]))*32
		if end > len(dir) {
			continue
		}
		var units []uint16
		for rec := offset + 32; rec < end; rec += 32 {
			if dir[rec]&0x7f != libxfat.EXFAT_DIRRECORD_DEL_FILENAME_EXT {
				continue
			}
			for j := 0; j < 15; j++ {
				units = append(units, binary.LittleEndian.Uint16(dir[rec+2+j*2:rec+4+j*2]))
			}
		}
		for len(units) > 0 && units[len(units)-1] == 0 {
			units = units[:len(units)-1]
		}
		if string(utf16.Decode(units)) == name {
			return dir[offset:end]
		}
	}
	t.Fatalf("no entry set named %q", name)
	return nil
}
