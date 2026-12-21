package test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/aoiflux/libxfat"
)

// Clusters used only by the truncated image, at the far end of the heap so that
// cutting the image short removes nothing else.
const (
	trShort  = 510 // a directory whose records end in its first cluster
	trTail   = 511 // a directory whose first cluster is full, so it needs the next
	trCut    = 512 // the first cluster the truncated image no longer holds
	trBitmap = 513 // where the $BitMap record is pointed, past the cut
)

// buildTruncatedImage returns the superfloppy volume cut short at cluster 512, as an
// acquisition that stopped early leaves it:
//
//	/short      clusters 510-512 by NoFatChain; one record, then end-of-directory
//	/tail       clusters 511-512 by NoFatChain; 511 is full of records, 512 is gone
//
// and with the $BitMap record pointed at cluster 513, so the allocation bitmap is
// gone too and the free-space sweep has nothing to classify clusters by. A real
// formatter puts the bitmap at the front of the heap; this one is at the back
// because that is the only way an image can lose its bitmap and keep its root.
func buildTruncatedImage(t *testing.T) []byte {
	t.Helper()

	image := buildSuperfloppyImage()

	fat := image[sfFatOffsetSector*sfSectorSize : (sfFatOffsetSector+sfFatSizeSectors)*sfSectorSize]
	setFat := func(cluster, next uint32) {
		binary.LittleEndian.PutUint32(fat[cluster*4:cluster*4+4], next)
	}
	clusterStart := func(cluster uint32) int {
		return sfHeapOffsetSector*sfSectorSize + int(cluster-2)*sfClusterSize
	}
	clusterAt := func(cluster uint32) []byte {
		start := clusterStart(cluster)
		return image[start : start+sfClusterSize]
	}

	copy(clusterAt(trShort), sfBuildEntrySet(sfEntrySet{name: "whole.txt", attrs: 0x20}))
	fillDirCluster(clusterAt(trTail), false)

	// The $BitMap record is the second record of the root.
	root := clusterAt(sfRootCluster)
	if root[32] != 0x81 {
		t.Fatalf("root record 1 is type %#x, want the $BitMap record", root[32])
	}
	binary.LittleEndian.PutUint32(root[32+20:32+24], trBitmap)
	setFat(trBitmap, 0xffffffff)

	offset := 0
	for offset < len(root) && root[offset] != 0x00 {
		offset += 32
	}
	for _, s := range []sfEntrySet{
		{name: "short", attrs: 0x10, cluster: trShort, size: 3 * sfClusterSize, noFatChain: true},
		{name: "tail", attrs: 0x10, cluster: trTail, size: 2 * sfClusterSize, noFatChain: true},
	} {
		records := sfBuildEntrySet(s)
		copy(root[offset:], records)
		offset += len(records)
	}

	return image[:clusterStart(trCut)]
}

// TestWalkTruncatedImageIsUnchanged pins what a walk of the truncated image reports
// without the new callbacks, and in doing so states both defects. /tail is listed
// with the 32 children its first cluster holds and no sign that a second cluster
// was never read; /short looks the same, though it lost nothing. And the sweep
// returns nil having swept nothing, because no cluster's allocation was known.
func TestWalkTruncatedImageIsUnchanged(t *testing.T) {
	fs := openSkipImage(t, buildTruncatedImage(t))

	paths := walkPaths(walkAll(t, fs, libxfat.WalkOptions{}))
	tail := 0
	for _, path := range paths {
		if strings.HasPrefix(path, "/tail/") {
			tail++
		}
	}
	if tail != fillDirClusterSets {
		t.Errorf("/tail reported %d children, want the %d its readable cluster holds", tail, fillDirClusterSets)
	}
	if !slices.Contains(paths, "/short/whole.txt") {
		t.Errorf("/short/whole.txt missing; walked %q", paths)
	}

	for _, record := range walkAll(t, fs, libxfat.WalkOptions{IncludeRecovered: true}) {
		if strings.HasPrefix(record.path, libxfat.RecoveredPath+"/") {
			t.Errorf("%s carved from a sweep that had no bitmap to classify clusters by", record.path)
		}
	}
}

// TestWalkOnSkipReportsPartialRead covers the one reason given for a directory the
// walk did descend: it could read only part of it. /tail ran off the end of the
// image before its end-of-directory record. /short ran off too, but only after
// its records had ended, so it lost nothing and is not reported.
func TestWalkOnSkipReportsPartialRead(t *testing.T) {
	fs := openSkipImage(t, buildTruncatedImage(t))

	records, skips := collectWalkAndSkips(t, fs, libxfat.WalkOptions{})

	tail := skipFor(t, skips, "/tail")
	if tail.reason != libxfat.SkipPartialRead {
		t.Errorf("/tail reason = %q, want %q", tail.reason, libxfat.SkipPartialRead)
	}
	if !errors.Is(tail.err, io.EOF) && !errors.Is(tail.err, libxfat.ErrEOF) {
		t.Errorf("/tail error = %v, want the end of the image that cut it short", tail.err)
	}
	if hasSkip(skips, "/short") {
		t.Errorf("/short was reported, but its records ended before the image did; skips %q", skipPaths(skips))
	}
	if len(skips) != 1 {
		t.Errorf("got skips %q, want only /tail", skipPaths(skips))
	}

	// What was read is still reported, after the skip that qualifies it.
	children := 0
	for _, record := range records {
		if strings.HasPrefix(record.path, "/tail/") {
			children++
		}
	}
	if children != fillDirClusterSets {
		t.Errorf("/tail reported %d children, want %d", children, fillDirClusterSets)
	}

	// The children past the cut were never delivered, so a walk that promised
	// every live entry or an error refuses /tail rather than returning nil, which
	// is what it did until v1.5.0 (XFAT-6). OnSkip is not called for it: nothing
	// was skipped, the walk stopped.
	calls := 0
	err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
		StopOnReadError: true,
		OnSkip: func(string, libxfat.Entry, libxfat.SkipReason, error) error {
			calls++
			return nil
		},
	}, func(string, uint32, libxfat.Entry) error { return nil })
	var strict *libxfat.SkipError
	if !errors.As(err, &strict) || strict.Path != "/tail" || strict.Reason != libxfat.SkipPartialRead {
		t.Errorf("with StopOnReadError: %v, want a SkipError for /tail's partial read", err)
	}
	if calls != 0 {
		t.Errorf("with StopOnReadError, OnSkip ran %d times for a walk that stopped", calls)
	}
}

// TestWalkOnSkipReportsPartialDeletedDescent is the deleted half: /split's first
// cluster is free and full, and its second has been taken again, so the descent
// keeps what the first held and stops.
func TestWalkOnSkipReportsPartialDeletedDescent(t *testing.T) {
	fs := openSkipImage(t, buildSkipImage(t))

	records, skips := collectWalkAndSkips(t, fs, libxfat.WalkOptions{
		IncludeDeleted:            true,
		DescendDeletedDirectories: true,
	})

	split := skipFor(t, skips, "/split")
	if split.reason != libxfat.SkipPartialRead {
		t.Errorf("/split reason = %q, want %q", split.reason, libxfat.SkipPartialRead)
	}
	if !errors.Is(split.err, libxfat.ErrDeletedEntry) {
		t.Errorf("/split error = %v, want one wrapping ErrDeletedEntry", split.err)
	}

	children := 0
	for _, record := range records {
		if strings.HasPrefix(record.path, "/split/") {
			children++
		}
	}
	if children != fillDirClusterSets {
		t.Errorf("/split reported %d children, want the %d its free cluster holds", children, fillDirClusterSets)
	}
}

// TestWalkOnRecoveredScanReportsTheSweep covers the sweep's own account of what it
// covered, which the carved entries alone do not carry.
func TestWalkOnRecoveredScanReportsTheSweep(t *testing.T) {
	sweep := func(t *testing.T, fs *libxfat.ExFAT) (*libxfat.RecoveredScanResult, []walkRecord) {
		t.Helper()
		calls := 0
		var got *libxfat.RecoveredScanResult
		var records []walkRecord
		err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
			IncludeRecovered: true,
			OnRecoveredScan: func(result *libxfat.RecoveredScanResult) error {
				calls++
				got = result
				for _, record := range records {
					if strings.HasPrefix(record.path, libxfat.RecoveredPath+"/") {
						t.Errorf("%s was reported before OnRecoveredScan", record.path)
					}
				}
				return nil
			},
		}, func(path string, parent uint32, entry libxfat.Entry) error {
			records = append(records, walkRecord{path, parent, entry})
			return nil
		})
		if err != nil {
			t.Fatalf("WalkWithOptions: %v", err)
		}
		if calls != 1 {
			t.Fatalf("OnRecoveredScan ran %d times, want exactly 1", calls)
		}
		return got, records
	}

	t.Run("whole bitmap", func(t *testing.T) {
		result, records := sweep(t, openSuperfloppy(t, true))
		if result.Truncated || result.ClustersUnclassified != 0 {
			t.Errorf("a readable bitmap reported a truncated sweep: %+v", result)
		}
		if result.ClustersSwept == 0 {
			t.Errorf("the sweep reports reading no clusters: %+v", result)
		}
		carved := slices.ContainsFunc(records, func(r walkRecord) bool {
			return strings.HasPrefix(r.path, libxfat.RecoveredPath+"/")
		})
		if !carved {
			t.Error("the sweep carved nothing from a volume with a known orphan")
		}
	})

	t.Run("bitmap lost to truncation", func(t *testing.T) {
		result, _ := sweep(t, openSkipImage(t, buildTruncatedImage(t)))
		if !result.Truncated {
			t.Errorf("a sweep with no readable bitmap did not report Truncated: %+v", result)
		}
		if result.ClustersUnclassified != sfClusterCount {
			t.Errorf("ClustersUnclassified = %d, want all %d", result.ClustersUnclassified, sfClusterCount)
		}
		if result.ClustersSwept != 0 {
			t.Errorf("ClustersSwept = %d, want 0: nothing was known to be free", result.ClustersSwept)
		}
	})
}

// Layouts for buildStraddleImage: three ways a directory's last cluster can be the
// one the image ends inside.
type straddleLayout int

const (
	straddleContiguous straddleLayout = iota // live, clusters 511-512 by NoFatChain
	straddleChained                          // live, clusters 509 -> 512 by the FAT
	straddleDeleted                          // deleted, clusters 511-512 by NoFatChain, both free
)

func (l straddleLayout) String() string {
	return [...]string{"contiguous", "chained", "deleted"}[l]
}

const (
	trChainHead = 509 // the chained layout's first cluster

	// straddleHalf cuts the image halfway through cluster 512, on a record
	// boundary: the first 64 records, 16 whole entry sets, survive.
	straddleHalf     = sfClusterSize / 2
	straddleHalfSets = straddleHalf / (4 * 32)
)

// straddleName names the sets in the cluster the image ends inside, so they
// cannot be mistaken for the full cluster's partial-entry-* sets.
func straddleName(i int) string {
	return "straddle-entry" + string(rune('a'+i/26)) + string(rune('a'+i%26))
}

// buildStraddleImage returns the superfloppy volume with one directory, /tail,
// whose first cluster is full of entry sets and whose second - cluster 512 - is
// full too, with the image cut cut bytes into that second cluster. A cut of zero
// is the boundary case buildTruncatedImage already covers; anything else leaves
// the last cluster straddling the end of the image.
func buildStraddleImage(t *testing.T, cut int, layout straddleLayout) []byte {
	t.Helper()

	image := buildSuperfloppyImage()
	deleted := layout == straddleDeleted
	first := uint32(trTail)
	set := sfEntrySet{name: "tail", attrs: 0x10, cluster: trTail, size: 2 * sfClusterSize, noFatChain: true}

	switch layout {
	case straddleContiguous:
		markClusterAllocated(image, trTail)
		markClusterAllocated(image, trCut)
	case straddleChained:
		first = trChainHead
		set = sfEntrySet{name: "tail", attrs: 0x10, cluster: trChainHead, size: 2 * sfClusterSize}
		setFatEntry(image, trChainHead, trCut)
		setFatEntry(image, trCut, 0xffffffff)
		markClusterAllocated(image, trChainHead)
		markClusterAllocated(image, trCut)
	case straddleDeleted:
		// Deletion freed both clusters, which is what lets the deleted descent
		// read them at all.
		set.deleted = true
	}

	fillDirCluster(heapCluster(image, first), deleted)
	tail := heapCluster(image, trCut)
	for i := range fillDirClusterSets {
		records := sfBuildEntrySet(sfEntrySet{name: straddleName(i), attrs: 0x20, deleted: deleted})
		copy(tail[i*len(records):], records)
	}
	newRootWriter(t, image).add(sfBuildEntrySet(set))

	return image[:heapClusterStart(trCut)+cut]
}

// TestWalkStraddlingTailIsPartialRead is XFAT-2. A directory cut short on a cluster
// boundary has always been a partial read, with the children that were read
// delivered. One whose last cluster straddles the end of the image came back from
// the read as io.ErrUnexpectedEOF rather than io.EOF, so the walk took it for an
// unreadable directory and delivered none of its children - not even the full
// cluster before the cut. A deleted directory lost everything in both cases.
func TestWalkStraddlingTailIsPartialRead(t *testing.T) {
	cases := []struct {
		layout   straddleLayout
		cut      int
		children int
		// dropped: the cut leaves a live set's primary and stream readable and its
		// name records gone, so the set is reported as well as the partial read.
		dropped bool
	}{
		{straddleContiguous, 0, fillDirClusterSets, false},
		{straddleContiguous, straddleHalf, fillDirClusterSets + straddleHalfSets, false},
		{straddleContiguous, straddleHalf + 16, fillDirClusterSets + straddleHalfSets, false},
		{straddleContiguous, straddleHalf + 2*32 + 16, fillDirClusterSets + straddleHalfSets, true},
		{straddleChained, 0, fillDirClusterSets, false},
		{straddleChained, straddleHalf, fillDirClusterSets + straddleHalfSets, false},
		{straddleChained, straddleHalf + 16, fillDirClusterSets + straddleHalfSets, false},
		{straddleDeleted, 0, fillDirClusterSets, false},
		{straddleDeleted, straddleHalf, fillDirClusterSets + straddleHalfSets, false},
		{straddleDeleted, straddleHalf + 16, fillDirClusterSets + straddleHalfSets, false},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/cut %d", tc.layout, tc.cut), func(t *testing.T) {
			fs := openSkipImage(t, buildStraddleImage(t, tc.cut, tc.layout))
			opts := libxfat.WalkOptions{}
			if tc.layout == straddleDeleted {
				opts = libxfat.WalkOptions{IncludeDeleted: true, DescendDeletedDirectories: true}
			}

			records, skips := collectWalkAndSkips(t, fs, opts)

			tail := skipFor(t, skips, "/tail")
			if tail.reason != libxfat.SkipPartialRead {
				t.Fatalf("/tail reason = %q (%v), want %q", tail.reason, tail.err, libxfat.SkipPartialRead)
			}
			wantEnd := io.ErrUnexpectedEOF
			if tc.cut == 0 {
				wantEnd = io.EOF
			}
			if !errors.Is(tail.err, wantEnd) {
				t.Errorf("/tail error = %v, want the end of the image (%v)", tail.err, wantEnd)
			}

			children := 0
			for _, record := range records {
				if strings.HasPrefix(record.path, "/tail/") {
					children++
				}
			}
			if children != tc.children {
				t.Errorf("/tail delivered %d children, want %d", children, tc.children)
			}

			others := 0
			for _, s := range skips {
				switch {
				case s.path == "/tail" && s.reason == libxfat.SkipPartialRead:
				case s.path == "/tail" && s.reason == libxfat.SkipEntrySetDropped && tc.dropped:
					if !strings.Contains(s.err.Error(), "end of the directory's data") {
						t.Errorf("the set the cut split was dropped for %v", s.err)
					}
				default:
					others++
				}
			}
			if others != 0 || (tc.dropped && len(skips) != 2) {
				t.Errorf("unexpected skips %q", skipPaths(skips))
			}
		})
	}
}

// shortChainCluster is the only cluster /shortchain's FAT chain reaches, though
// its DataLength claims two.
const shortChainCluster = 90

// buildShortChainImage returns the superfloppy volume with /shortchain: a
// FAT-chained directory whose DataLength is two clusters, whose first cluster is
// full of entry sets with no end-of-directory record, and whose FAT entry says the
// chain ends there.
func buildShortChainImage(t *testing.T) []byte {
	t.Helper()

	image := buildSuperfloppyImage()
	setFatEntry(image, shortChainCluster, 0xffffffff)
	markClusterAllocated(image, shortChainCluster)
	fillDirCluster(heapCluster(image, shortChainCluster), false)
	newRootWriter(t, image).add(sfBuildEntrySet(sfEntrySet{
		name: "shortchain", attrs: 0x10, cluster: shortChainCluster, size: 2 * sfClusterSize,
	}))
	return image
}

// TestWalkShortChainIsPartialRead is XFAT-5. A chain that reaches its end-of-chain
// marker is a complete chain as far as the FAT is concerned, so the read returned
// no error; the directory had not reached its end-of-directory record either, and
// nothing compared what was read with what the DataLength claims. The walk
// delivered the first cluster's children as if they were all of them.
func TestWalkShortChainIsPartialRead(t *testing.T) {
	fs := openSkipImage(t, buildShortChainImage(t))

	records, skips := collectWalkAndSkips(t, fs, libxfat.WalkOptions{})

	short := skipFor(t, skips, "/shortchain")
	if short.reason != libxfat.SkipPartialRead {
		t.Fatalf("/shortchain reason = %q, want %q", short.reason, libxfat.SkipPartialRead)
	}
	if !errors.Is(short.err, libxfat.ErrTruncatedChain) {
		t.Errorf("/shortchain error = %v, want ErrTruncatedChain", short.err)
	}
	if len(skips) != 1 {
		t.Errorf("got skips %q, want only /shortchain", skipPaths(skips))
	}

	children := 0
	for _, record := range records {
		if strings.HasPrefix(record.path, "/shortchain/") {
			children++
		}
	}
	if children != fillDirClusterSets {
		t.Errorf("/shortchain delivered %d children, want the %d its one cluster holds", children, fillDirClusterSets)
	}
}

// bitmapBeforeTheCut is where TestMetadataStreamEndingBeforeTheCutIsRead moves the
// $BitMap: the last cluster of the heap, so the image can be cut inside it.
const bitmapBeforeTheCut = 512

// TestMetadataStreamEndingBeforeTheCutIsRead pins a consequence of reading the part
// of a cluster the image ends inside, which XFAT-2 needed for directories. A
// metadata stream is read only to its recorded length, so when the image ends
// inside its last cluster but after its last byte, every byte it records is there.
// The read used to fail regardless, because the cluster's slack was missing; it now
// returns the stream.
func TestMetadataStreamEndingBeforeTheCutIsRead(t *testing.T) {
	want, err := openSuperfloppy(t, true).AllocatedClusters()
	if err != nil {
		t.Fatalf("AllocatedClusters on the whole image: %v", err)
	}

	image := buildSuperfloppyImage()
	// The bitmap for 512 clusters is 64 bytes.
	bitmapLength := sfClusterCount / 8
	copy(heapCluster(image, bitmapBeforeTheCut), heapCluster(image, sfBitmapCluster)[:bitmapLength])
	root := heapCluster(image, sfRootCluster)
	if root[32] != 0x81 {
		t.Fatalf("root record 1 is type %#x, want the $BitMap record", root[32])
	}
	binary.LittleEndian.PutUint32(root[32+20:32+24], bitmapBeforeTheCut)
	setFatEntry(image, bitmapBeforeTheCut, 0xffffffff)

	// Half a cluster in: well past the bitmap's bytes, well short of the cluster's.
	image = image[:heapClusterStart(bitmapBeforeTheCut)+sfClusterSize/2]

	got, err := openSkipImage(t, image).AllocatedClusters()
	if err != nil {
		t.Fatalf("AllocatedClusters with the image cut after the bitmap's last byte: %v", err)
	}
	if got != want {
		t.Errorf("AllocatedClusters = %d, want %d", got, want)
	}
}

func TestWalkOnRecoveredScanErrorStopsTheWalk(t *testing.T) {
	fs := openSuperfloppy(t, true)

	sentinel := errors.New("refuse the sweep")
	err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
		IncludeRecovered: true,
		OnRecoveredScan:  func(*libxfat.RecoveredScanResult) error { return sentinel },
	}, func(path string, _ uint32, _ libxfat.Entry) error {
		if strings.HasPrefix(path, libxfat.RecoveredPath+"/") {
			t.Errorf("%s was reported after OnRecoveredScan refused the sweep", path)
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("WalkWithOptions = %v, want OnRecoveredScan's own error", err)
	}
}
