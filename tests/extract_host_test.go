package test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aoiflux/libxfat"
)

// victimContent is what a file outside the destination holds before an extraction
// that must not touch it.
const victimContent = "untouched"

// snapshotTree maps every path beneath root to what is there: a file's bytes, a
// symlink's target, or a marker for a directory. Two snapshots that compare equal
// mean nothing beneath root was created, removed, written or relinked.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()

	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0, d.Type()&fs.ModeIrregular != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[rel] = "link -> " + target
		case d.IsDir():
			out[rel] = "dir"
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

// wantSameTree reports every difference between two snapshots.
func wantSameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()

	for _, rel := range slices.Sorted(maps.Keys(before)) {
		if got, ok := after[rel]; !ok {
			t.Errorf("%s: %s was removed", what, rel)
		} else if got != before[rel] {
			t.Errorf("%s: %s changed from %q to %q", what, rel, before[rel], got)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[rel]; !ok {
			t.Errorf("%s: %s was created", what, rel)
		}
	}
}

// outsideVictim makes base/outside holding one file, and returns the directory and
// the file. It stands for anything an extraction must not reach.
func outsideVictim(t *testing.T, base string) (dir, victim string) {
	t.Helper()

	dir = filepath.Join(base, "outside")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	victim = filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte(victimContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, victim
}

// TestExtractAllFilesCleanVolume pins the ordinary case: a healthy volume extracts
// with a nil error, every entry has one record, and the only entries not written
// are the metadata streams, which are not files.
func TestExtractAllFilesCleanVolume(t *testing.T) {
	vol := openSuperfloppy(t, true)
	dst := t.TempDir()

	records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{})
	if err != nil {
		t.Fatalf("extract = %v, want nil", err)
	}
	for _, r := range records {
		switch {
		case r.Path == "/$BitMap" || r.Path == "/$UpCase":
			if r.Outcome != libxfat.OutcomeNotApplicable || r.HostPath != "" {
				t.Errorf("%q: %q at %q, want not-applicable with nothing created", r.Path, r.Outcome, r.HostPath)
			}
		case r.Outcome != libxfat.OutcomeExtracted || r.Err != nil:
			t.Errorf("%q: %q (%v), want extracted", r.Path, r.Outcome, r.Err)
		}
	}

	got := wantOutcome(t, records, "/docs/nested/deep.bin", libxfat.OutcomeExtracted, nil)
	if want := filepath.Join("docs", "nested", "deep.bin"); got.HostPath != want {
		t.Errorf("deep.bin HostPath = %q, want %q", got.HostPath, want)
	}
	if got.Written != 5000 {
		t.Errorf("deep.bin Written = %d, want 5000", got.Written)
	}
	if got := wantOutcome(t, records, "/$MBR", libxfat.OutcomeExtracted, nil); got.HostPath != "$MBR" {
		t.Errorf("$MBR HostPath = %q, want $MBR", got.HostPath)
	}
}

// TestExtractAllFilesSecondRunTouchesNothing covers extracting twice into one
// directory. The second run must not overwrite a byte of the first - including a
// file changed in between, which stands for anything already in the destination -
// and must say, entry by entry, that it wrote nothing.
func TestExtractAllFilesSecondRunTouchesNothing(t *testing.T) {
	vol := openSuperfloppy(t, true)
	dst := t.TempDir()

	if err := vol.ExtractAllFiles(context.Background(), dst); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dst, "readme.txt"), []byte("sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, dst)

	records, err := extractWithRecords(t, vol, dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("second run = %v, want ErrExtractionIncomplete", err)
	}
	wantSameTree(t, "second run", before, snapshotTree(t, dst))

	for _, r := range records {
		if !isPrimary(r) {
			t.Errorf("%q: unexpected %q record (%v)", r.Path, r.Outcome, r.Err)
			continue
		}
		topLevel := strings.Count(r.Path, "/") == 1
		switch {
		case r.Outcome == libxfat.OutcomeNotApplicable:
		case r.Outcome != libxfat.OutcomeRefused:
			t.Errorf("%q: %q, want refused", r.Path, r.Outcome)
		case topLevel && !errors.Is(r.Err, fs.ErrExist):
			t.Errorf("%q: %v, want fs.ErrExist", r.Path, r.Err)
		case !topLevel && !errors.Is(r.Err, libxfat.ErrParentNotExtracted):
			t.Errorf("%q: %v, want ErrParentNotExtracted", r.Path, r.Err)
		}
	}
}

// TestExtractAllFilesDoesNotFollowSymlinks covers links planted in the destination
// before extraction: a directory link to somewhere else, a file link to a file
// somewhere else, and a link to nothing. Following any of them writes outside the
// destination. Each is refused as already existing, and nothing outside changes.
func TestExtractAllFilesDoesNotFollowSymlinks(t *testing.T) {
	base := t.TempDir()
	outside, victim := outsideVictim(t, base)
	dst := filepath.Join(base, "out")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	nowhere := filepath.Join(base, "nowhere")
	if err := os.Symlink(outside, filepath.Join(dst, "docs")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	for link, target := range map[string]string{"readme.txt": victim, "unwritten.bin": nowhere} {
		if err := os.Symlink(target, filepath.Join(dst, link)); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotTree(t, outside)

	records, err := extractWithRecords(t, openSuperfloppy(t, true), dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}

	wantSameTree(t, "outside", before, snapshotTree(t, outside))
	if _, err := os.Lstat(nowhere); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dangling link's target was created (%v)", err)
	}
	for _, path := range []string{"/docs", "/readme.txt", "/unwritten.bin"} {
		wantOutcome(t, records, path, libxfat.OutcomeRefused, fs.ErrExist)
	}
	wantOutcome(t, records, "/docs/notes.txt", libxfat.OutcomeRefused, libxfat.ErrParentNotExtracted)
	wantOutcome(t, records, "/threerun.bin", libxfat.OutcomeExtracted, nil)
}

// TestExtractAllFilesDoesNotFollowJunctions is the symlink case for the Windows
// directory junction, which needs no privilege to create and which path checks
// built for symlinks have historically missed.
func TestExtractAllFilesDoesNotFollowJunctions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("directory junctions are a Windows feature")
	}
	base := t.TempDir()
	outside, _ := outsideVictim(t, base)
	dst := filepath.Join(base, "out")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dst, "docs"), outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create a junction here: %v: %s", err, out)
	}
	before := snapshotTree(t, outside)

	records, err := extractWithRecords(t, openSuperfloppy(t, true), dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}
	wantSameTree(t, "outside", before, snapshotTree(t, outside))
	wantOutcome(t, records, "/docs", libxfat.OutcomeRefused, fs.ErrExist)
	wantOutcome(t, records, "/docs/notes.txt", libxfat.OutcomeRefused, libxfat.ErrParentNotExtracted)
}

// TestExtractAllFilesDoesNotWriteThroughHardLinks covers a hard link planted at a
// target path. It is not a link anything can see through - the path simply is the
// other file - so only refusing to open an existing path protects it.
func TestExtractAllFilesDoesNotWriteThroughHardLinks(t *testing.T) {
	base := t.TempDir()
	_, victim := outsideVictim(t, base)
	dst := filepath.Join(base, "out")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(dst, "readme.txt")); err != nil {
		t.Skipf("cannot create hard links here: %v", err)
	}

	records, err := extractWithRecords(t, openSuperfloppy(t, true), dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != victimContent {
		t.Errorf("victim holds %q (%v), want %q", got, err, victimContent)
	}
	wantOutcome(t, records, "/readme.txt", libxfat.OutcomeRefused, fs.ErrExist)
}

// TestExtractAllFilesFollowsALinkedDestination pins the one link extraction does
// follow: the destination itself, which the caller chose.
func TestExtractAllFilesFollowsALinkedDestination(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}

	if err := openSuperfloppy(t, true).ExtractAllFiles(context.Background(), link); err != nil {
		t.Fatalf("extract into a linked destination: %v", err)
	}
	wantContent(t, real, "readme.txt", bytes.Repeat([]byte("R"), 100))
}

// TestExtractAllFilesCreatesTheDestination pins that a destination that does not
// exist yet is created, parents and all, as it always has been.
func TestExtractAllFilesCreatesTheDestination(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "a", "b")
	if err := openSuperfloppy(t, true).ExtractAllFiles(context.Background(), dst); err != nil {
		t.Fatalf("extract into a new destination: %v", err)
	}
	wantContent(t, dst, "readme.txt", bytes.Repeat([]byte("R"), 100))
}

// TestExtractAllFilesReportsWhatTheWalkSkipped covers a directory the walk could
// not deliver whole. It used to become an empty directory on disk with a nil
// error, which reads as a directory that was empty on the volume.
func TestExtractAllFilesReportsWhatTheWalkSkipped(t *testing.T) {
	t.Run("directories", func(t *testing.T) {
		records, err := extractWithRecords(t, openSkipImage(t, buildSkipImage(t)), t.TempDir(), libxfat.ExtractOptions{})
		if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
			t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
		}
		for path, reason := range map[string]libxfat.SkipReason{
			"/baddir":           libxfat.SkipReadError,
			"/fardir":           libxfat.SkipInvalidCluster,
			"/outer/inner/loop": libxfat.SkipRevisit,
			"/" + skBlankName:   libxfat.SkipReadError,
		} {
			var found bool
			for _, r := range recordsAt(records, path) {
				if r.Outcome != libxfat.OutcomeContentsNotWalked {
					continue
				}
				found = true
				if r.Skip != reason || !errors.Is(r.Err, libxfat.ErrDirectoryNotWalked) {
					t.Errorf("%q: skip %q (%v), want %q with ErrDirectoryNotWalked", path, r.Skip, r.Err, reason)
				}
			}
			if !found {
				t.Errorf("%q has no contents-not-walked record", path)
			}
		}
		wantOutcome(t, records, "/after.txt", libxfat.OutcomeExtracted, nil)
	})

	t.Run("entry sets", func(t *testing.T) {
		image, drops := buildDropImage(t)
		records, err := extractWithRecords(t, openDropImage(t, image, false), t.TempDir(), libxfat.ExtractOptions{})
		if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
			t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
		}
		for _, want := range drops {
			var found bool
			for _, r := range recordsAt(records, want.dir) {
				if r.Skip != libxfat.SkipEntrySetDropped || r.Entry.EntrySlotIndex() != want.slot {
					continue
				}
				found = true
				if r.Outcome != libxfat.OutcomeContentsNotWalked || !errors.Is(r.Err, libxfat.ErrEntrySetDropped) {
					t.Errorf("%q slot %d: %q (%v), want contents-not-walked with ErrEntrySetDropped",
						want.dir, want.slot, r.Outcome, r.Err)
				}
			}
			if !found {
				t.Errorf("the set dropped from %q at slot %d has no record", want.dir, want.slot)
			}
		}
		wantOutcome(t, records, "/drops/good-2.txt", libxfat.OutcomeExtracted, nil)
		wantOutcome(t, records, "/after.txt", libxfat.OutcomeExtracted, nil)
	})
}

// TestExtractAllFilesReportsEveryDamagedFile covers several damaged files in one
// volume. Each is written as far as it can be located and reported on its own:
// returning only the first failure hid every later one.
func TestExtractAllFilesReportsEveryDamagedFile(t *testing.T) {
	vol := openDamaged(t)
	dst := t.TempDir()

	err := vol.ExtractAllFiles(context.Background(), dst)
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("ExtractAllFiles = %v, want ErrExtractionIncomplete", err)
	}
	failed := map[string]*libxfat.ExtractError{}
	for _, x := range extractErrors(t, err) {
		failed[x.Path] = x
	}
	if got := slices.Sorted(maps.Keys(failed)); !slices.Equal(got, []string{"/broken.bin", "/looped.bin"}) {
		t.Fatalf("failures %q, want /broken.bin and /looped.bin", got)
	}
	for path, x := range failed {
		if x.Outcome != libxfat.OutcomeIncomplete {
			t.Errorf("%q: %q, want incomplete", path, x.Outcome)
		}
		if x.HostPath != strings.TrimPrefix(path, "/") {
			t.Errorf("%q: HostPath %q, want the file it was written to", path, x.HostPath)
		}
	}
	if !errors.Is(failed["/broken.bin"], libxfat.ErrTruncatedChain) {
		t.Errorf("broken.bin: %v, want ErrTruncatedChain", failed["/broken.bin"])
	}

	// What was located is kept: two of broken.bin's three clusters.
	info, err := os.Stat(filepath.Join(dst, "broken.bin"))
	if err != nil {
		t.Fatalf("broken.bin was not written: %v", err)
	}
	if want := int64(2 * sfClusterSize); info.Size() != want {
		t.Errorf("broken.bin holds %d bytes, want the %d that were located", info.Size(), want)
	}
}

// TestExtractOnEntryContract pins what OnEntry promises: one primary record per
// walked entry, in walk order; a summary error rather than the records over again;
// and an error of its own that stops the extraction and comes back unchanged.
func TestExtractOnEntryContract(t *testing.T) {
	img := buildNamesImage(t)
	vol := openNamesImage(t, img.image)

	var walked []string
	if err := vol.Walk(context.Background(), func(path string, _ uint32, _ libxfat.Entry) error {
		walked = append(walked, path)
		return nil
	}); err != nil {
		t.Fatalf("Walk: %v", err)
	}

	records, err := extractWithRecords(t, vol, t.TempDir(), libxfat.ExtractOptions{})
	var primaries []string
	var failures int
	for _, r := range records {
		if isPrimary(r) {
			primaries = append(primaries, r.Path)
		}
		if r.Outcome != libxfat.OutcomeExtracted && r.Outcome != libxfat.OutcomeNotApplicable {
			failures++
		}
	}
	if !slices.Equal(primaries, walked) {
		t.Errorf("primary records for\n%q\nwant one per walked entry, in walk order:\n%q", primaries, walked)
	}
	if !errors.Is(err, libxfat.ErrExtractionIncomplete) {
		t.Fatalf("extract = %v, want ErrExtractionIncomplete", err)
	}
	var one *libxfat.ExtractError
	if errors.As(err, &one) {
		t.Errorf("with OnEntry set the error carries %v; the records went to OnEntry", one)
	}
	if want := ": " + strconv.Itoa(failures); !strings.HasSuffix(err.Error(), want) {
		t.Errorf("summary %q does not count the %d failures", err, failures)
	}

	stop := errors.New("stop here")
	var seen int
	err = vol.ExtractAllFilesWithOptions(context.Background(), t.TempDir(), libxfat.ExtractOptions{
		OnEntry: func(libxfat.ExtractRecord) error {
			seen++
			if seen == 3 {
				return stop
			}
			return nil
		},
	})
	if err != stop {
		t.Errorf("an OnEntry error came back as %v, want it unchanged", err)
	}
	if seen != 3 {
		t.Errorf("OnEntry was called %d times, want 3: its error should have stopped extraction", seen)
	}
}

// TestExtractAllFilesWithOptionsNilContext keeps the package's rule that a nil
// context is an error, not a silent context.Background(), and that nothing is
// created when it is.
func TestExtractAllFilesWithOptionsNilContext(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out")
	//nolint:staticcheck // a nil context is the case under test
	err := openSuperfloppy(t, true).ExtractAllFilesWithOptions(nil, dst, libxfat.ExtractOptions{})
	if !errors.Is(err, libxfat.ErrNilContext) {
		t.Fatalf("extract with a nil context = %v, want ErrNilContext", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the destination was created despite the nil context (%v)", err)
	}
}

// TestExtractEntryContentRefusesAnExistingPath covers the caller-chosen path:
// whatever is already there - a file, a link to a file elsewhere, a link to
// nothing - is left as it is and reported, never truncated or followed.
func TestExtractEntryContentRefusesAnExistingPath(t *testing.T) {
	vol := openSuperfloppy(t, true)
	entry := entryNamed(t, vol, "readme.txt")

	t.Run("file", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "readme.txt")
		if err := os.WriteFile(dst, []byte("sentinel"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := vol.ExtractEntryContent(entry, dst); !errors.Is(err, fs.ErrExist) {
			t.Errorf("ExtractEntryContent over an existing file = %v, want fs.ErrExist", err)
		}
		wantContent(t, filepath.Dir(dst), "readme.txt", []byte("sentinel"))
	})

	t.Run("links", func(t *testing.T) {
		base := t.TempDir()
		_, victim := outsideVictim(t, base)
		nowhere := filepath.Join(base, "nowhere")
		for link, target := range map[string]string{"to-victim": victim, "to-nowhere": nowhere} {
			path := filepath.Join(base, link)
			if err := os.Symlink(target, path); err != nil {
				t.Skipf("cannot create symlinks here: %v", err)
			}
			if err := vol.ExtractEntryContent(entry, path); !errors.Is(err, fs.ErrExist) {
				t.Errorf("ExtractEntryContent through %s = %v, want fs.ErrExist", link, err)
			}
		}
		if got, err := os.ReadFile(victim); err != nil || string(got) != victimContent {
			t.Errorf("victim holds %q (%v), want %q", got, err, victimContent)
		}
		if _, err := os.Lstat(nowhere); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the dangling link's target was created (%v)", err)
		}
	})
}
