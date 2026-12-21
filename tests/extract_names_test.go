package test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/aoiflux/libxfat"
)

// Clusters used only by the extraction images, clear of the superfloppy's (2-30),
// the damaged image's (31-52), the skip image's (60-70), the drop image's (80-82),
// the walk fuzz base's (100-101) and the truncated image's (510-513).
const (
	exCrafted  = 120 // /crafted
	exDotDot   = 121 // /crafted/..
	exBadDir   = 122 // /crafted/bad:dir
	exSlashDir = 123 // /crafted/x/y, one directory whose name holds a slash
	exReserved = 124 // /crafted/$BitMap, a real directory under a name the library gives a metadata entry
	exContent  = 130 // the first of the clusters holding the crafted files' content, one each

	// exContentSize is every crafted file's length. Each file's bytes are unique to
	// it, so a test can tell which entry's content ended up under which name.
	exContentSize = 16
)

// Names in the crafted image, by the rule each one tests.
const (
	exPlain     = "plain.txt"
	exColon     = "a:b"      // an NTFS alternate data stream on Windows
	exBackslash = `a\b`      // a path separator on Windows
	exSlash     = "sub/name" // a path separator everywhere
	exControl   = "x\x01y"
	exNul       = "NUL"
	exNulExt    = "nul .txt"
	exComSup    = "COM¹"
	exSpace     = "space"
	exSpaceTail = "space "
	exDot       = "dot"
	exDotTail   = "dot."
	exUpper     = "Case.txt"
	exLower     = "case.txt"
	exDup       = "dup.txt"
)

// namesImage is the crafted volume and what each of its files holds.
type namesImage struct {
	image   []byte
	content map[string][]byte // walk path -> bytes, for every crafted file
	dupSlot []uint32          // the slots of the two dup.txt sets, in disk order
}

// buildNamesImage returns the superfloppy volume with a /crafted directory holding
// one entry set for each name a host can mishandle:
//
//	/crafted/plain.txt         an ordinary name, extracted everywhere
//	/crafted/NUL, COM¹, "nul .txt"
//	                           Windows device names
//	/crafted/space, "space "   a pair Windows would merge by stripping the space
//	/crafted/dot, "dot."       likewise for the dot
//	/crafted/a:b, a\b, sub/name, x<U+0001>y
//	                           characters exFAT forbids in a name
//	/crafted/Case.txt, case.txt
//	                           a pair a case-insensitive host cannot hold apart
//	/crafted/dup.txt, dup.txt  two sets with one name, which no host can hold apart
//	/crafted/..                a directory named "..", holding b.txt
//	/crafted/bad:dir           a directory with a forbidden name, holding child.txt
//	/crafted/x/y               one directory whose name holds a slash, holding z.txt
//	/crafted/$BitMap           a real directory, holding hidden.txt, under a name
//	                           the library also gives a metadata entry
//
// The names are in that order on disk, so a host that merges two of them would
// let the second overwrite the first.
func buildNamesImage(t *testing.T) namesImage {
	t.Helper()

	img := namesImage{image: buildSuperfloppyImage(), content: map[string][]byte{}}
	image := img.image
	for _, cluster := range []uint32{exCrafted, exDotDot, exBadDir, exSlashDir, exReserved} {
		setFatEntry(image, cluster, 0xffffffff)
		markClusterAllocated(image, cluster)
	}

	next := uint32(exContent)
	file := func(w *dirWriter, dir, name string) uint32 {
		cluster := next
		next++
		setFatEntry(image, cluster, 0xffffffff)
		markClusterAllocated(image, cluster)
		data := heapCluster(image, cluster)[:exContentSize]
		copy(data, fmt.Sprintf("file-%02d---------", cluster-exContent))
		img.content[dir+"/"+name] = bytes.Clone(data)
		return w.add(sfBuildEntrySet(sfEntrySet{
			name: name, attrs: 0x20, cluster: cluster, size: exContentSize, noFatChain: true,
		}))
	}
	dir := func(w *dirWriter, name string, cluster uint32) *dirWriter {
		w.add(sfBuildEntrySet(sfEntrySet{name: name, attrs: 0x10, cluster: cluster, size: sfClusterSize}))
		return &dirWriter{t: t, dir: heapCluster(image, cluster)}
	}

	crafted := dir(newRootWriter(t, image), "crafted", exCrafted)
	for _, name := range []string{
		exPlain, exNul, exComSup, exNulExt, exSpace, exSpaceTail, exDot, exDotTail,
		exColon, exBackslash, exSlash, exControl, exUpper, exLower,
	} {
		file(crafted, "/crafted", name)
	}

	// The second dup.txt gets different bytes from the first, so a test can see
	// which of them the extracted file holds.
	img.dupSlot = append(img.dupSlot, file(crafted, "/crafted", exDup))
	first := img.content["/crafted/"+exDup]
	img.dupSlot = append(img.dupSlot, file(crafted, "/crafted", exDup))
	img.content["/crafted/"+exDup] = first

	file(dir(crafted, "..", exDotDot), "/crafted/..", "b.txt")
	file(dir(crafted, "bad:dir", exBadDir), "/crafted/bad:dir", "child.txt")
	file(dir(crafted, "x/y", exSlashDir), "/crafted/x/y", "z.txt")
	file(dir(crafted, "$BitMap", exReserved), "/crafted/$BitMap", "hidden.txt")

	return img
}

func openNamesImage(t *testing.T, image []byte) *libxfat.ExFAT {
	t.Helper()

	vol, err := libxfat.Open(libxfat.Source{
		Reader:                bytes.NewReader(image),
		Size:                  int64(len(image)),
		Strict:                true,
		IgnorePartitionOffset: true,
	})
	if err != nil {
		t.Fatalf("open the names image: %v", err)
	}
	return vol
}

// extractWithRecords extracts with an OnEntry that keeps every record.
func extractWithRecords(t *testing.T, vol *libxfat.ExFAT, dst string, opts libxfat.ExtractOptions) ([]libxfat.ExtractRecord, error) {
	t.Helper()

	var records []libxfat.ExtractRecord
	opts.OnEntry = func(r libxfat.ExtractRecord) error {
		records = append(records, r)
		return nil
	}
	err := vol.ExtractAllFilesWithOptions(context.Background(), dst, opts)
	return records, err
}

// isPrimary reports whether r is the one record every walked entry gets.
func isPrimary(r libxfat.ExtractRecord) bool {
	switch r.Outcome {
	case libxfat.OutcomeExtracted, libxfat.OutcomeIncomplete,
		libxfat.OutcomeRefused, libxfat.OutcomeNotApplicable:
		return true
	}
	return false
}

// recordsAt returns the records for path, primary first, in the order they came.
func recordsAt(records []libxfat.ExtractRecord, path string) []libxfat.ExtractRecord {
	var out []libxfat.ExtractRecord
	for _, r := range records {
		if r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// wantOutcome checks that path has exactly one primary record, with outcome want
// and an error matching cause, and returns it.
func wantOutcome(t *testing.T, records []libxfat.ExtractRecord, path string, want libxfat.ExtractOutcome, cause error) libxfat.ExtractRecord {
	t.Helper()

	var primaries []libxfat.ExtractRecord
	for _, r := range recordsAt(records, path) {
		if isPrimary(r) {
			primaries = append(primaries, r)
		}
	}
	if len(primaries) != 1 {
		t.Errorf("%q has %d primary records, want 1: %+v", path, len(primaries), primaries)
		if len(primaries) == 0 {
			return libxfat.ExtractRecord{}
		}
	}
	got := primaries[0]
	if got.Outcome != want {
		t.Errorf("%q: outcome %q (%v), want %q", path, got.Outcome, got.Err, want)
	}
	if cause == nil && got.Err != nil {
		t.Errorf("%q: error %v, want none", path, got.Err)
	}
	if cause != nil && !errors.Is(got.Err, cause) {
		t.Errorf("%q: error %v, want one matching %v", path, got.Err, cause)
	}
	return got
}

// listNames returns the names in dir, sorted.
func listNames(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// wantContent checks that the host file at rel holds exactly want.
func wantContent(t *testing.T, dst, rel string, want []byte) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(dst, rel))
	if err != nil {
		t.Errorf("%s: %v", rel, err)
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s holds %q, want %q", rel, got, want)
	}
}

// extractErrors unpacks the joined error ExtractAllFiles returns.
func extractErrors(t *testing.T, err error) []*libxfat.ExtractError {
	t.Helper()

	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("error %v (%T) is not a joined error", err, err)
	}
	var out []*libxfat.ExtractError
	for _, e := range joined.Unwrap() {
		x, ok := e.(*libxfat.ExtractError)
		if !ok {
			t.Errorf("joined error holds %v (%T), want only *ExtractError", e, e)
			continue
		}
		out = append(out, x)
	}
	return out
}

// windowsRulesApply is whether extraction applies the Windows name rules here
// without being asked.
var windowsRulesApply = runtime.GOOS == "windows"

// TestExtractAllFilesRefusesIllegalNames covers the names no host should be handed:
// characters exFAT forbids, and the two names that mean a directory rather than an
// entry. Each is refused once, by name, with everything beneath it, while every
// other entry is still extracted. It holds on every host.
func TestExtractAllFilesRefusesIllegalNames(t *testing.T) {
	img := buildNamesImage(t)
	vol := openNamesImage(t, img.image)
	base := t.TempDir()
	dst := filepath.Join(base, "out")

	err := vol.ExtractAllFiles(context.Background(), dst)
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("ExtractAllFiles = %v, want ErrExtractionIncomplete", err)
	}

	byPath := map[string][]*libxfat.ExtractError{}
	for _, x := range extractErrors(t, err) {
		byPath[x.Path] = append(byPath[x.Path], x)
	}
	wantOne := func(path string, cause error) {
		t.Helper()
		got := byPath[path]
		if len(got) != 1 {
			t.Errorf("%q has %d errors %v, want 1", path, len(got), got)
			return
		}
		if got[0].Outcome != libxfat.OutcomeRefused || !errors.Is(got[0], cause) {
			t.Errorf("%q: %v, want refused with %v", path, got[0], cause)
		}
		if got[0].HostPath != "" {
			t.Errorf("%q: HostPath %q, want empty for an entry that was not created", path, got[0].HostPath)
		}
	}
	for _, name := range []string{exColon, exBackslash, exSlash, exControl, "..", "bad:dir", "x/y"} {
		wantOne("/crafted/"+name, libxfat.ErrNameRefused)
	}
	for _, path := range []string{"/crafted/../b.txt", "/crafted/bad:dir/child.txt", "/crafted/x/y/z.txt"} {
		wantOne(path, libxfat.ErrParentNotExtracted)
	}

	// The parent a refusal names is the directory the volume put the entry in,
	// which a path split on "/" would get wrong for x/y.
	if got := byPath["/crafted/x/y/z.txt"]; len(got) == 1 && !strings.Contains(got[0].Error(), `"/crafted/x/y"`) {
		t.Errorf("z.txt's refusal %q does not name its parent /crafted/x/y", got[0])
	}

	// Nothing escaped or was misplaced: the destination is the only thing created
	// beside it, b.txt did not land at the top, and no component of a refused name
	// became a directory.
	if got := listNames(t, base); !slices.Equal(got, []string{"out"}) {
		t.Errorf("beside the destination: %q, want only out", got)
	}
	for _, rel := range []string{"b.txt", filepath.Join("crafted", "sub"), filepath.Join("crafted", "x"), filepath.Join("crafted", "a")} {
		if _, err := os.Lstat(filepath.Join(dst, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists (%v): part of a refused name was created", rel, err)
		}
	}

	wantContent(t, dst, filepath.Join("crafted", exPlain), img.content["/crafted/"+exPlain])
	wantContent(t, dst, "readme.txt", bytes.Repeat([]byte("R"), 100))
}

// TestExtractAllFilesWindowsNameRules covers the names Win32 cannot store as
// themselves: device names, which open a device, and a trailing dot or space,
// which Win32 strips so that "space " would overwrite "space". They are refused on
// Windows, and on any host when PortableNames asks; elsewhere they are ordinary
// names and are extracted.
func TestExtractAllFilesWindowsNameRules(t *testing.T) {
	img := buildNamesImage(t)
	windowsOnly := []string{exNul, exComSup, exNulExt, exSpaceTail, exDotTail}

	for _, portable := range []bool{false, true} {
		t.Run(fmt.Sprintf("portable=%v", portable), func(t *testing.T) {
			vol := openNamesImage(t, img.image)
			dst := t.TempDir()
			records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{PortableNames: portable})
			if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
				t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
			}

			rules := windowsRulesApply || portable
			for _, name := range windowsOnly {
				path := "/crafted/" + name
				if rules {
					wantOutcome(t, records, path, libxfat.OutcomeRefused, libxfat.ErrNameRefused)
					continue
				}
				got := wantOutcome(t, records, path, libxfat.OutcomeExtracted, nil)
				if got.HostPath != filepath.Join("crafted", name) {
					t.Errorf("%q: HostPath %q, want %q", path, got.HostPath, filepath.Join("crafted", name))
				}
				wantContent(t, dst, filepath.Join("crafted", name), img.content[path])
			}

			// Whatever happened to their neighbours, the plain names hold their own
			// bytes: nothing stripped down to them overwrote them.
			for _, name := range []string{exSpace, exDot} {
				wantOutcome(t, records, "/crafted/"+name, libxfat.OutcomeExtracted, nil)
				wantContent(t, dst, filepath.Join("crafted", name), img.content["/crafted/"+name])
			}
		})
	}
}

// caseInsensitive reports whether dir's filesystem folds case, by creating one
// name and looking for it under another.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()

	probe := filepath.Join(dir, "case-probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatalf("probe %s: %v", dir, err)
	}
	defer os.Remove(probe)
	_, err := os.Stat(filepath.Join(dir, "CASE-PROBE"))
	return err == nil
}

// TestExtractAllFilesCollisionsAreReported covers two entries the host cannot hold
// apart: two sets with one name, which no host can, and two names differing only
// in case, which a case-insensitive host cannot. The first is extracted under its
// own name and keeps its own bytes; the second is refused with fs.ErrExist rather
// than overwriting it. On a case-sensitive host the case pair is two files.
func TestExtractAllFilesCollisionsAreReported(t *testing.T) {
	img := buildNamesImage(t)
	vol := openNamesImage(t, img.image)
	dst := t.TempDir()
	folds := caseInsensitive(t, dst)

	records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}

	dups := recordsAt(records, "/crafted/"+exDup)
	if len(dups) != 2 {
		t.Fatalf("dup.txt has %d records, want 2: %+v", len(dups), dups)
	}
	for i, r := range dups {
		if r.Entry.EntrySlotIndex() != img.dupSlot[i] {
			t.Errorf("dup.txt record %d is for slot %d, want %d", i, r.Entry.EntrySlotIndex(), img.dupSlot[i])
		}
	}
	if dups[0].Outcome != libxfat.OutcomeExtracted {
		t.Errorf("first dup.txt: %q (%v), want extracted", dups[0].Outcome, dups[0].Err)
	}
	if dups[1].Outcome != libxfat.OutcomeRefused || !errors.Is(dups[1].Err, fs.ErrExist) {
		t.Errorf("second dup.txt: %q (%v), want refused with fs.ErrExist", dups[1].Outcome, dups[1].Err)
	}
	wantContent(t, dst, filepath.Join("crafted", exDup), img.content["/crafted/"+exDup])

	wantOutcome(t, records, "/crafted/"+exUpper, libxfat.OutcomeExtracted, nil)
	wantContent(t, dst, filepath.Join("crafted", exUpper), img.content["/crafted/"+exUpper])
	if folds {
		wantOutcome(t, records, "/crafted/"+exLower, libxfat.OutcomeRefused, fs.ErrExist)
	} else {
		wantOutcome(t, records, "/crafted/"+exLower, libxfat.OutcomeExtracted, nil)
		wantContent(t, dst, filepath.Join("crafted", exLower), img.content["/crafted/"+exLower])
	}

	// A refusal is the collision being reported, so it is not also a name the host
	// altered: nothing that was created is missing from its directory.
	for _, r := range records {
		if r.Outcome == libxfat.OutcomeNameAltered {
			t.Errorf("%q reported as altered: %v", r.Path, r.Err)
		}
	}
}

// TestExtractAllFilesDescendsReservedNameDirectory covers a real directory whose
// name the library also gives one of its own metadata entries. The walk used to
// deliver it without entering it, so its contents could not be extracted. It is an
// ordinary directory, extracted with everything in it.
func TestExtractAllFilesDescendsReservedNameDirectory(t *testing.T) {
	img := buildNamesImage(t)
	vol := openNamesImage(t, img.image)
	dst := t.TempDir()

	// The other crafted names are refused, so the extraction as a whole is not
	// complete; this directory's part of it is.
	records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}

	const dir, hidden = "/crafted/$BitMap", "/crafted/$BitMap/hidden.txt"
	if got := recordsAt(records, dir); len(got) != 1 {
		t.Errorf("%s has %d records, want 1: %+v", dir, len(got), got)
	}
	wantOutcome(t, records, dir, libxfat.OutcomeExtracted, nil)
	wantOutcome(t, records, hidden, libxfat.OutcomeExtracted, nil)
	wantContent(t, dst, strings.TrimPrefix(hidden, "/"), img.content[hidden])
}
