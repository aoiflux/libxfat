package libxfat

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// newTestExtraction is an extraction into a fresh directory that keeps every
// record it emits.
func newTestExtraction(t *testing.T, opts ExtractOptions) (*extraction, string, *[]ExtractRecord) {
	t.Helper()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	var records []ExtractRecord
	opts.OnEntry = func(r ExtractRecord) error {
		records = append(records, r)
		return nil
	}
	x := &extraction{root: root, opts: opts, stack: []*extractDir{{path: "/", ok: true}}}
	return x, dir, &records
}

// TestVerifyNamesReportsANameTheHostDoesNotList covers the case the name rules
// cannot predict: the host stored an entry under a name other than the one it
// was created with. No host this suite runs on does that to the names it uses,
// so the host's side is set up directly - the directory holds "stored" while the
// extraction believes it created both "stored" and "asked".
func TestVerifyNamesReportsANameTheHostDoesNotList(t *testing.T) {
	x, dir, records := newTestExtraction(t, ExtractOptions{})
	if err := os.WriteFile(filepath.Join(dir, "stored"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	created := &extractDir{created: []createdEntry{
		{path: "/stored", rel: "stored", entry: Entry{name: "stored"}},
		{path: "/asked", rel: "asked", entry: Entry{name: "asked"}},
	}}

	if err := x.verifyNames(created); err != nil {
		t.Fatalf("verifyNames: %v", err)
	}
	if len(*records) != 1 {
		t.Fatalf("got %d records %+v, want one, for /asked", len(*records), *records)
	}
	got := (*records)[0]
	if got.Path != "/asked" || got.HostPath != "asked" || got.Outcome != OutcomeNameAltered || !errors.Is(got.Err, ErrNameAltered) {
		t.Errorf("record %+v, want /asked at asked, name-altered with ErrNameAltered", got)
	}
	if x.failures != 1 {
		t.Errorf("failures = %d, want 1: an altered name is not a whole extraction", x.failures)
	}
}

// TestVerifyNamesReportsAnUnlistableDirectory covers a directory that cannot be
// listed: nothing in it can be confirmed, so each entry says so, with the cause.
func TestVerifyNamesReportsAnUnlistableDirectory(t *testing.T) {
	x, _, records := newTestExtraction(t, ExtractOptions{})
	gone := &extractDir{rel: "gone", created: []createdEntry{
		{path: "/gone/a", rel: filepath.Join("gone", "a"), entry: Entry{name: "a"}},
		{path: "/gone/b", rel: filepath.Join("gone", "b"), entry: Entry{name: "b"}},
	}}

	if err := x.verifyNames(gone); err != nil {
		t.Fatalf("verifyNames: %v", err)
	}
	if len(*records) != 2 {
		t.Fatalf("got %d records %+v, want one per entry", len(*records), *records)
	}
	for _, r := range *records {
		if r.Outcome != OutcomeNameAltered || !errors.Is(r.Err, ErrNameAltered) || !errors.Is(r.Err, fs.ErrNotExist) {
			t.Errorf("%s: %q (%v), want name-altered wrapping ErrNameAltered and the listing error", r.Path, r.Outcome, r.Err)
		}
	}
}

// TestVerifyNamesCanBeSkipped pins SkipNameVerification: no listing, no record.
func TestVerifyNamesCanBeSkipped(t *testing.T) {
	x, _, records := newTestExtraction(t, ExtractOptions{SkipNameVerification: true})
	gone := &extractDir{rel: "gone", created: []createdEntry{{path: "/gone/a", rel: "a", entry: Entry{name: "a"}}}}

	if err := x.verifyNames(gone); err != nil || len(*records) != 0 {
		t.Errorf("verifyNames with verification off = %v and %d records, want nil and none", err, len(*records))
	}
}

// TestExtractionRefusesAnEntryWithNoDirectory pins the guard on the walk's order:
// an entry deeper than any directory the extraction has seen has nowhere it can
// honestly go, so extraction stops instead of placing it.
func TestExtractionRefusesAnEntryWithNoDirectory(t *testing.T) {
	x, dir, _ := newTestExtraction(t, ExtractOptions{})

	if err := x.visit("/a/b/c.txt", 2, 0, Entry{etype: EXFAT_DIRRECORD_FILEDIR, name: "c.txt"}); err == nil {
		t.Fatal("visit placed an entry two levels below the destination with no directory above it")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("destination holds %d entries (%v), want none", len(entries), err)
	}
}
