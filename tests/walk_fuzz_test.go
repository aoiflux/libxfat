package test

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/aoiflux/libxfat"
)

// The fuzz base adds one directory to the superfloppy: /big, chained across two
// clusters, so a damaged FAT link can cut a directory short. The clusters are clear
// of every other fixture's.
const (
	fuzzBigCluster     = 100
	fuzzBigTailCluster = 101
	fuzzBigTailSets    = 4

	// fuzzOpSize is the bytes one mutation takes from the fuzz input:
	// kind, target, variant, then an eight-byte value.
	fuzzOpSize = 11
	// fuzzMaxOps bounds how many mutations one run applies. Two is enough for the
	// interactions that matter - a truncation on top of a rewritten record - and
	// keeps a failing input readable.
	fuzzMaxOps = 2

	fatFree = 0x00000000
	fatBad  = 0xfffffff7
	fatEOC  = 0xffffffff
)

// The mutations FuzzWalkNeverLosesSilently applies. Each damages the volume in a
// way the library can detect, so a walk that loses something to it must say so.
//
// Deliberately absent are the mutations that produce a different valid volume:
// rewriting a type byte or a SecondaryCount (a set can become a legitimate
// deletion), a directory's FirstCluster (a cross-link the walk reports as a
// revisit, which is not an omission) or a directory's DataLength (a directory
// legitimately ends where its data does). On a correct library those lose entries
// without an error, and the property below would be false.
const (
	opTruncate = iota // cut the image short
	opStream          // rewrite a file's stream FirstCluster or DataLength
	opChecksum        // corrupt a live set's checksum
	opFAT             // set a directory cluster's FAT entry to free, bad or end of chain
	opKinds
)

// fuzzBase is the unmutated volume and what a walk of it delivers.
type fuzzBase struct {
	image []byte
	paths []string
	// streams are the offsets of the stream extension records of live files.
	streams []int
	// primaries are the offsets of every live file entry set's primary record.
	primaries []int
	// dirClusters are the clusters of every live directory, the root included.
	dirClusters []uint32
	// bigPrimary and bigCluster index /big's set in primaries and its first
	// cluster in dirClusters, for the seeds.
	bigPrimary, bigCluster int
	// truncateLimit is the end of the last cluster anything is read from; cutting
	// beyond it changes nothing the walk reads.
	truncateLimit int
}

// buildFuzzBase lays /big into the superfloppy - a full first cluster, so the
// directory must go on to its second, and a few sets in the second - and walks it
// once for the reference listing.
func buildFuzzBase(tb testing.TB) fuzzBase {
	tb.Helper()

	image := buildSuperfloppyImage()
	setFatEntry(image, fuzzBigCluster, fuzzBigTailCluster)
	setFatEntry(image, fuzzBigTailCluster, fatEOC)
	markClusterAllocated(image, fuzzBigCluster)
	markClusterAllocated(image, fuzzBigTailCluster)

	newRootWriter(tb, image).add(sfBuildEntrySet(sfEntrySet{
		name: "big", attrs: 0x10, cluster: fuzzBigCluster, size: 2 * sfClusterSize,
	}))
	fillDirCluster(heapCluster(image, fuzzBigCluster), false)
	tail := &dirWriter{t: tb, dir: heapCluster(image, fuzzBigTailCluster)}
	for i := range fuzzBigTailSets {
		tail.add(sfBuildEntrySet(sfEntrySet{name: "big-tail-" + string(rune('a'+i)) + ".txt", attrs: 0x20}))
	}

	base := fuzzBase{
		image:         image,
		dirClusters:   []uint32{sfRootCluster, fuzzBigTailCluster},
		truncateLimit: heapClusterStart(fuzzBigTailCluster + 1),
	}

	fs := openFuzzImage(tb, image, false)
	if fs == nil {
		tb.Fatalf("the fuzz base does not open")
	}
	err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
		OnSkip: func(path string, _ libxfat.Entry, reason libxfat.SkipReason, err error) error {
			tb.Fatalf("the fuzz base is not healthy: %s %q: %v", reason, path, err)
			return nil
		},
	}, func(path string, _ uint32, e libxfat.Entry) error {
		base.paths = append(base.paths, path)
		offset, ok := e.EntrySetOffset()
		if !ok || e.EntryType() != libxfat.EXFAT_DIRRECORD_FILEDIR {
			return nil
		}
		if image[offset] != libxfat.EXFAT_DIRRECORD_FILEDIR {
			tb.Fatalf("%s: EntrySetOffset %d does not hold a primary record", path, offset)
		}
		base.primaries = append(base.primaries, int(offset))
		if path == "/big" {
			base.bigPrimary, base.bigCluster = len(base.primaries)-1, len(base.dirClusters)
		}
		if e.IsDir() {
			base.dirClusters = append(base.dirClusters, e.FirstCluster())
		} else {
			base.streams = append(base.streams, int(offset)+32)
		}
		return nil
	})
	if err != nil {
		tb.Fatalf("walk the fuzz base: %v", err)
	}
	return base
}

// openFuzzImage opens image, or returns nil when Open refuses it - which is a
// loud failure, not a silent one, and so is never a counterexample.
func openFuzzImage(tb testing.TB, image []byte, rejectChecksumMismatch bool) *libxfat.ExFAT {
	tb.Helper()

	fs, err := libxfat.Open(libxfat.Source{
		Reader:                 bytes.NewReader(image),
		Size:                   int64(len(image)),
		Strict:                 true,
		IgnorePartitionOffset:  true,
		RejectChecksumMismatch: rejectChecksumMismatch,
	})
	if err != nil {
		return nil
	}
	return fs
}

// mutate applies up to fuzzMaxOps mutations decoded from ops to a copy of the
// base image. Truncation is applied last, whatever its position, so a rewrite
// never indexes past the end of an image already cut.
func (b fuzzBase) mutate(ops []byte) []byte {
	image := bytes.Clone(b.image)
	cut := len(image)

	for n := 0; n < fuzzMaxOps && len(ops) >= fuzzOpSize; n++ {
		op := ops[:fuzzOpSize]
		ops = ops[fuzzOpSize:]

		target, variant := int(op[1]), op[2]
		value := binary.LittleEndian.Uint64(op[3:])

		switch op[0] % opKinds {
		case opTruncate:
			cut = min(cut, int(value%uint64(b.truncateLimit+1)))
		case opStream:
			stream := image[b.streams[target%len(b.streams)]:]
			if variant%2 == 0 {
				binary.LittleEndian.PutUint32(stream[20:24], uint32(value))
			} else {
				binary.LittleEndian.PutUint64(stream[24:32], value)
			}
		case opChecksum:
			// Or-ing in 1 keeps the flip from being a no-op.
			image[b.primaries[target%len(b.primaries)]+2] ^= variant | 1
		case opFAT:
			link := [...]uint32{fatFree, fatBad, fatEOC}[int(variant)%3]
			setFatEntry(image, b.dirClusters[target%len(b.dirClusters)], link)
		}
	}
	return image[:cut]
}

// FuzzWalkNeverLosesSilently is the walk's contract as a property. Against a
// volume damaged in a way the library can detect:
//
//   - with StopOnReadError, a walk that returns nil delivered every path the
//     undamaged volume has;
//   - without it, a walk that returns nil having lost a path called OnSkip at
//     least once.
//
// The first is what a change-detection pass relies on to refuse a volume it
// cannot compare; the second is what lets it compare the rest and say what it
// could not.
func FuzzWalkNeverLosesSilently(f *testing.F) {
	base := buildFuzzBase(f)

	op := func(kind, target, variant byte, value uint64) []byte {
		b := []byte{kind, target, variant}
		return binary.LittleEndian.AppendUint64(b, value)
	}
	join := func(ops ...[]byte) []byte { return bytes.Join(ops, nil) }

	f.Add([]byte{}, false, false)
	// The image ends inside /big's second cluster, mid-record.
	f.Add(op(opTruncate, 0, 0, uint64(heapClusterStart(fuzzBigTailCluster)+48)), true, false)
	// /big's chain ends after its first cluster.
	f.Add(op(opFAT, byte(base.bigCluster), 2, 0), true, false)
	// A file's stream claims more than the heap holds.
	f.Add(op(opStream, 0, 1, 1<<40), true, false)
	// A directory's set fails its checksum and the caller refuses such sets.
	f.Add(op(opChecksum, byte(base.bigPrimary), 0x5a, 0), false, true)
	// A rewritten stream in an image that is then cut inside the root.
	f.Add(join(op(opStream, 1, 0, 7), op(opTruncate, 0, 0, uint64(heapClusterStart(sfRootCluster)+200))), false, false)

	f.Fuzz(func(t *testing.T, ops []byte, strict, reject bool) {
		fs := openFuzzImage(t, base.mutate(ops), reject)
		if fs == nil {
			return
		}

		delivered := make(map[string]bool, len(base.paths))
		skips := 0
		err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
			StopOnReadError: strict,
			OnSkip: func(string, libxfat.Entry, libxfat.SkipReason, error) error {
				skips++
				return nil
			},
		}, func(path string, _ uint32, _ libxfat.Entry) error {
			delivered[path] = true
			return nil
		})
		if err != nil {
			return
		}

		var missing []string
		for _, path := range base.paths {
			if !delivered[path] {
				missing = append(missing, path)
			}
		}
		switch {
		case len(missing) == 0:
		case strict:
			t.Fatalf("a StopOnReadError walk returned nil without delivering %q", missing)
		case skips == 0:
			t.Fatalf("a walk returned nil without delivering %q, and OnSkip was never called", missing)
		}
	})
}
