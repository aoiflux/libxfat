package test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/aoiflux/libxfat"
)

// Clusters used only by the reserved-names image, clear of the superfloppy's
// (2-30), the damaged image's (31-52), the skip image's (60-70), the drop image's
// (80-82), the walk fuzz base's (100-101), the extraction image's (120-149) and the
// truncated image's (510-513).
const (
	rsDirCluster      = 160 // /reserved
	rsFirstDirCluster = 161 // the first of the directories inside it, one per reserved name
	rsOrphanCluster   = 170 // /$OrphanFiles, a real directory beside the synthetic one
	rsFirstContent    = 171 // the first of the clusters holding the files' content, one each

	// rsContentSize is every file's length. Each file's bytes are unique to it, so
	// a test can tell which entry's content it was handed.
	rsContentSize = 16

	// rsOrphanChild is the file inside the real root $OrphanFiles.
	rsOrphanChild = "evidence.txt"
)

// reservedNames are the names the library gives the entries it reports for the
// volume's own metadata and for the regions it describes. exFAT reserves none of
// them: each is a legal file name, and a volume can hold a real file or directory
// under any of them.
var reservedNames = []string{
	libxfat.BITMAP, libxfat.UPCASE, libxfat.VOLUME_GUID, libxfat.TEXFAT, libxfat.ACT,
	libxfat.MBR, libxfat.FAT1, libxfat.FAT2, libxfat.ORPHANFILES,
}

// reservedImage is the volume and what each of its files holds.
type reservedImage struct {
	image   []byte
	content map[string][]byte // walk path -> bytes, for every file added
}

// buildReservedImage returns the superfloppy volume with real entry sets under
// every reserved name:
//
//	/reserved/<name>/<name>     for each reserved name, a directory holding a file,
//	                            both called by that name
//	/$OrphanFiles/evidence.txt  a real directory in the root, beside the synthetic
//	                            $OrphanFiles, where a name like it is least noticed
//
// Nothing in it is damaged. It is a healthy volume, so a walk must deliver all of it
// and every reader must treat these entries as the files and directories they are.
func buildReservedImage(t *testing.T) reservedImage {
	t.Helper()

	img := reservedImage{image: buildSuperfloppyImage(), content: map[string][]byte{}}
	image := img.image
	claim := func(cluster uint32) {
		setFatEntry(image, cluster, 0xffffffff)
		markClusterAllocated(image, cluster)
	}

	next := uint32(rsFirstContent)
	file := func(w *dirWriter, dir, name string) {
		cluster := next
		next++
		claim(cluster)
		data := heapCluster(image, cluster)[:rsContentSize]
		copy(data, fmt.Sprintf("reserved-%02d-----", cluster-rsFirstContent))
		img.content[dir+"/"+name] = bytes.Clone(data)
		w.add(sfBuildEntrySet(sfEntrySet{
			name: name, attrs: 0x20, cluster: cluster, size: rsContentSize, noFatChain: true,
		}))
	}
	dir := func(w *dirWriter, name string, cluster uint32) *dirWriter {
		claim(cluster)
		w.add(sfBuildEntrySet(sfEntrySet{name: name, attrs: 0x10, cluster: cluster, size: sfClusterSize}))
		return &dirWriter{t: t, dir: heapCluster(image, cluster)}
	}

	root := newRootWriter(t, image)
	reserved := dir(root, "reserved", rsDirCluster)
	for i, name := range reservedNames {
		file(dir(reserved, name, rsFirstDirCluster+uint32(i)), "/reserved/"+name, name)
	}
	file(dir(root, libxfat.ORPHANFILES, rsOrphanCluster), "/"+libxfat.ORPHANFILES, rsOrphanChild)

	return img
}

// TestWalkDescendsReservedNameDirectories pins a silent loss on a healthy volume.
// The library told its own metadata entries apart by name, so the walk handed a
// real directory called $BitMap, $MBR or $OrphanFiles to the callback and never
// entered it: no OnSkip, and a nil return even under StopOnReadError. Everything
// under it was missing from the walk, and so from any comparison built on one.
func TestWalkDescendsReservedNameDirectories(t *testing.T) {
	img := buildReservedImage(t)

	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("StopOnReadError=%t", strict), func(t *testing.T) {
			vol := openNamesImage(t, img.image)
			seen, skips := collectWalkAndSkips(t, vol, libxfat.WalkOptions{StopOnReadError: strict})
			if len(skips) != 0 {
				t.Errorf("a healthy volume reported skips: %q", skipPaths(skips))
			}

			delivered := map[string]int{}
			for _, r := range seen {
				delivered[r.path]++
			}
			for _, path := range slices.Sorted(maps.Keys(img.content)) {
				if delivered[path] != 1 {
					t.Errorf("%s was delivered %d times, want once", path, delivered[path])
				}
			}
			// The real $OrphanFiles and the synthetic one share a path. Both are
			// reported; only the real one is entered, since the synthetic one has
			// no clusters to read.
			if got := delivered["/"+libxfat.ORPHANFILES]; got != 2 {
				t.Errorf("/%s was delivered %d times, want 2: the real directory and the synthetic one",
					libxfat.ORPHANFILES, got)
			}
		})
	}
}

// TestReservedNamesDoNotMakeAnEntryMetadata checks the classification the walk
// relies on, through every reader that consults it. The library knows its own
// metadata entries by record type: 0x81 and 0x82 for the bitmap and up-case
// table, 0xA0, 0xA1 and 0xE2 for the volume GUID, TexFAT and ACT records, and 0xFF
// for the entries it invents. A real file or directory record is therefore
// ordinary whatever it is called. Going by name, ReadDir listed such a directory
// as empty, OpenEntry refused such a file as invalid, ContiguousFiles left it out,
// and the name-hash checks said it had no hash.
func TestReservedNamesDoNotMakeAnEntryMetadata(t *testing.T) {
	img := buildReservedImage(t)
	vol := openNamesImage(t, img.image)

	root, err := vol.ReadRootDir()
	if err != nil {
		t.Fatalf("ReadRootDir: %v", err)
	}
	reserved, err := vol.ReadDir(findEntry(t, root, "reserved"))
	if err != nil {
		t.Fatalf("ReadDir(/reserved): %v", err)
	}
	dirs := map[string]libxfat.Entry{}
	for _, dir := range reserved {
		dirs["/reserved/"+dir.Name()] = dir
	}
	for _, entry := range root {
		if entry.Name() == libxfat.ORPHANFILES && entry.EntryType() == libxfat.EXFAT_DIRRECORD_FILEDIR {
			dirs["/"+entry.Name()] = entry
		}
	}
	if len(dirs) != len(reservedNames)+1 {
		t.Fatalf("found %d of the %d reserved-name directories: %q",
			len(dirs), len(reservedNames)+1, slices.Sorted(maps.Keys(dirs)))
	}

	for _, path := range slices.Sorted(maps.Keys(dirs)) {
		dir := dirs[path]
		wantOrdinary(t, vol, path, dir)
		if dir.NonParsable() {
			t.Errorf("%s: NonParsable() = true for a real directory", path)
		}

		children, err := vol.ReadDir(dir)
		if err != nil {
			t.Errorf("ReadDir(%s): %v", path, err)
			continue
		}
		if len(children) != 1 {
			t.Errorf("ReadDir(%s) listed %d entries, want 1", path, len(children))
			continue
		}
		child := path + "/" + children[0].Name()
		want, ok := img.content[child]
		if !ok {
			t.Errorf("ReadDir(%s) listed %q, which the image does not hold", path, children[0].Name())
			continue
		}
		wantOrdinary(t, vol, child, children[0])
		if !children[0].IsContiguousFile() {
			t.Errorf("%s: IsContiguousFile() = false, so ContiguousFiles leaves it out", child)
		}
		wantEntryContent(t, vol, child, children[0], want)
	}
}

// TestExtractAllFilesExtractsReservedNames follows the same volume through
// extraction: every file under a reserved name is written with its own bytes. The
// one entry not extracted is the synthetic $OrphanFiles, an empty placeholder the
// walk delivers after the real directory of that name, which already stands where
// it would go. That is reported, as any collision is, rather than merged.
func TestExtractAllFilesExtractsReservedNames(t *testing.T) {
	img := buildReservedImage(t)
	vol := openNamesImage(t, img.image)
	dst := t.TempDir()

	records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Errorf("extract = %v, want ErrExtractionIncomplete for the synthetic $OrphanFiles", err)
	}
	for _, path := range slices.Sorted(maps.Keys(img.content)) {
		wantOutcome(t, records, path, libxfat.OutcomeExtracted, nil)
		wantContent(t, dst, strings.TrimPrefix(path, "/"), img.content[path])
	}

	var failed []libxfat.ExtractRecord
	for _, r := range records {
		if r.Outcome != libxfat.OutcomeExtracted && r.Outcome != libxfat.OutcomeNotApplicable {
			failed = append(failed, r)
		}
	}
	if len(failed) != 1 {
		t.Fatalf("%d records are failures, want 1: %+v", len(failed), failed)
	}
	if r := failed[0]; r.Path != "/"+libxfat.ORPHANFILES || !r.Entry.IsVirtualEntry() || !errors.Is(r.Err, fs.ErrExist) {
		t.Errorf("failure %q at %s (virtual %t): %v; want the synthetic /%s refused with fs.ErrExist",
			r.Outcome, r.Path, r.Entry.IsVirtualEntry(), r.Err, libxfat.ORPHANFILES)
	}
}

// wantOrdinary checks that a real file or directory record is classified as one.
func wantOrdinary(t *testing.T, vol *libxfat.ExFAT, path string, entry libxfat.Entry) {
	t.Helper()

	if got := entry.EntryType(); got != libxfat.EXFAT_DIRRECORD_FILEDIR {
		t.Fatalf("%s: record type %#x, want %#x", path, got, libxfat.EXFAT_DIRRECORD_FILEDIR)
	}
	for _, c := range []struct {
		method string
		got    bool
	}{
		{"IsSpecialFile", entry.IsSpecialFile()},
		{"IsVirtualEntry", entry.IsVirtualEntry()},
		{"IsBitmapUpcase", entry.IsBitmapUpcase()},
		{"IsMetadataStream", entry.IsMetadataStream()},
		{"IsInvalid", entry.IsInvalid()},
	} {
		if c.got {
			t.Errorf("%s: %s() = true for a file or directory record", path, c.method)
		}
	}
	if _, ok := entry.RecordedNameHash(); !ok {
		t.Errorf("%s: RecordedNameHash() reports no hash", path)
	}
	if err := vol.VerifyNameHash(entry); err != nil {
		t.Errorf("%s: VerifyNameHash: %v", path, err)
	}
}

// wantEntryContent checks that the library reads exactly want from entry.
func wantEntryContent(t *testing.T, vol *libxfat.ExFAT, path string, entry libxfat.Entry, want []byte) {
	t.Helper()

	f, err := vol.OpenEntry(entry)
	if err != nil {
		t.Errorf("OpenEntry(%s): %v", path, err)
		return
	}
	got, err := io.ReadAll(f)
	if err != nil {
		t.Errorf("read %s: %v", path, err)
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s holds %q, want %q", path, got, want)
	}
}
