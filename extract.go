package libxfat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// ExtractOptions tunes ExtractAllFilesWithOptions. The zero value is what
// ExtractAllFiles uses.
type ExtractOptions struct {
	// PortableNames applies the Windows name rules on every host: a name ending in
	// a dot or a space, and a device name such as NUL or COM1 with or without an
	// extension, is refused. They always apply on Windows. Set it when the
	// destination is a Windows filesystem reached from another host - an NTFS or
	// exFAT mount, or /mnt/c under WSL - or when an extraction must produce the
	// same files wherever it runs.
	PortableNames bool

	// SkipNameVerification turns off the check that the host lists every entry
	// under exactly the name it was created with. The check costs one directory
	// listing per directory extracted and catches what no rule can predict: a
	// host that normalises Unicode, folds case, or maps characters when it stores
	// a name, so that the extracted file is no longer under the volume's name.
	SkipNameVerification bool

	// OnEntry is called with the outcome of every entry the walk reaches, in walk
	// order, and with the supplementary records described at ExtractRecord. Use
	// it to keep an audit trail, or to build a manifest without holding every
	// failure in memory.
	//
	// When it is set, failures are reported to it alone, and the error returned
	// at the end only counts them. An error it returns stops the extraction and
	// is returned unchanged.
	OnEntry func(ExtractRecord) error
}

// ExtractOutcome says what extraction did with one entry.
type ExtractOutcome string

const (
	// OutcomeExtracted: the entry was created under its own name and, for a
	// file, every byte the volume records was written.
	OutcomeExtracted ExtractOutcome = "extracted"

	// OutcomeIncomplete: the file was created but not all of its content could
	// be read - a broken or truncated chain, or a read error. What was located is
	// on disk at HostPath; Written says how much. HostPath is empty when the
	// content could not be opened at all and nothing was created.
	OutcomeIncomplete ExtractOutcome = "incomplete"

	// OutcomeRefused: nothing was created for the entry. Its name broke a rule
	// (ErrNameRefused), a directory above it was not extracted
	// (ErrParentNotExtracted), or the host refused to create it - fs.ErrExist
	// when something is already at the path, which is never overwritten.
	OutcomeRefused ExtractOutcome = "refused"

	// OutcomeNotApplicable: the entry has no file to write, such as the volume's
	// $BitMap and $UpCase streams. It is reported so that every entry the walk
	// reaches has a record, and is not a failure. ExtractEntryContent writes
	// those streams to a path the caller chooses.
	OutcomeNotApplicable ExtractOutcome = "not-applicable"

	// OutcomeContentsNotWalked is a supplementary record for a directory whose
	// contents the walk did not deliver whole, so they could not be extracted.
	// Skip carries the walk's reason and Err wraps ErrDirectoryNotWalked and the
	// walk's error. For SkipEntrySetDropped, Path is the directory that held the
	// set, Entry is what was assembled of it, and Err wraps ErrEntrySetDropped.
	OutcomeContentsNotWalked ExtractOutcome = "contents-not-walked"

	// OutcomeNameAltered is a supplementary record for an entry that was created,
	// but that the host does not list under the name it was created with. Err
	// wraps ErrNameAltered.
	OutcomeNameAltered ExtractOutcome = "name-altered"
)

// ExtractRecord is the account of one entry, or one finding about it, that
// extraction gives OnEntry.
//
// Every entry the walk reaches gets exactly one primary record, whose Outcome is
// OutcomeExtracted, OutcomeIncomplete, OutcomeRefused or OutcomeNotApplicable.
// OutcomeContentsNotWalked and OutcomeNameAltered are supplementary records that
// follow it for the same path.
type ExtractRecord struct {
	// Path is the entry's path as Walk reports it, built from the names the volume
	// records. It is the evidence name, whatever was or was not created on disk.
	// An entry whose name records held nothing usable appears, here and on disk,
	// under the placeholder the walk gives it; Entry.HasSyntheticName says so.
	Path string
	// HostPath is where the entry was created, relative to the destination and
	// with the host's separators. It is empty when nothing was created.
	HostPath string
	// Entry is the entry itself, for its identity and metadata.
	Entry Entry
	// Outcome is what happened to it.
	Outcome ExtractOutcome
	// Skip is the walk's reason, for OutcomeContentsNotWalked.
	Skip SkipReason
	// Written is the number of content bytes written.
	Written int64
	// Err says why the outcome is not OutcomeExtracted, and is nil when it is or
	// when it is OutcomeNotApplicable.
	Err error
}

// ExtractError is one entry that was not extracted whole, as ExtractAllFiles
// returns it inside an errors.Join. It matches ErrExtractionIncomplete and
// unwraps to its cause, so errors.Is(err, fs.ErrExist) or
// errors.Is(err, ErrNameRefused) can be asked of the joined error as a whole.
type ExtractError struct {
	Path     string
	HostPath string
	Entry    Entry
	Outcome  ExtractOutcome
	Err      error
}

func (e *ExtractError) Error() string {
	return fmt.Sprintf("%s %q: %v", e.Outcome, e.Path, e.Err)
}

// Unwrap returns the cause, so errors.Is and errors.As see through to it.
func (e *ExtractError) Unwrap() error { return e.Err }

// Is reports whether target is ErrExtractionIncomplete, which every ExtractError
// matches.
func (e *ExtractError) Is(target error) bool { return target == ErrExtractionIncomplete }

// extractDirPerm and extractFilePerm are the modes extraction creates with, before
// the umask. They are what os.MkdirAll and os.Create used when extraction was
// built on them, so moving off those calls changed no permission.
const (
	extractDirPerm  = 0o755
	extractFilePerm = 0o666
)

// ExtractAllFilesWithOptions writes every file in the volume's live directory tree
// beneath dstdir, reproducing the directory structure, and accounts for every
// entry it reaches.
//
// # What is written
//
// Each directory and file the walk reaches is created under the name the volume
// records, as one path component inside dstdir. Deleted entries are not extracted;
// see ExtractAllFiles. The synthetic $MBR, $FAT1 and $FAT2 are written as files and
// $OrphanFiles as an empty directory, because they are part of what the walk
// reports; the $BitMap and $UpCase streams are reported as OutcomeNotApplicable.
//
// dstdir is created if it does not exist. It is the caller's choice, so the path
// to it is trusted, links included. Nothing beneath it is:
//
//   - Nothing that already exists is overwritten, followed or reused. A file,
//     directory, symbolic link, junction or hard link already at a target path is
//     left as it is and the entry is refused with an error matching fs.ErrExist.
//     Extracting twice into one directory therefore writes nothing the second
//     time, and says so for every entry.
//   - Every path is resolved through an os.Root opened on dstdir, so no entry is
//     created outside it, whatever the volume's names say or links do.
//   - A name exFAT forbids - one holding a control character or any of
//     "*/:<>?\| - is refused on every host, as are "." and "..". On Windows, and
//     wherever ExtractOptions.PortableNames is set, so is a name Win32 would store
//     as something else: one ending in a dot or a space, or a device name such as
//     NUL or COM1, with or without an extension. Every refusal wraps
//     ErrNameRefused and says which rule the name broke.
//   - A directory that is not created takes its whole subtree with it: every entry
//     beneath it is refused with ErrParentNotExtracted, naming it.
//   - Two entries the host cannot hold apart - one name recorded twice, or two
//     names differing only in case on a host that ignores case - are extracted
//     once, under the first, and the second is refused with fs.ErrExist.
//
// A name is refused rather than altered, because the name is evidence. Use
// ExtractEntryContent to write a refused entry's content to a path of your
// choosing.
//
// # What is reported
//
// Every entry the walk reaches gets one ExtractRecord, and so does every finding
// about one: a directory whose contents the walk could not deliver whole, and an
// entry the host does not list under the name it was created with. See
// ExtractOutcome.
//
// Without ExtractOptions.OnEntry, a nil error means every entry was written whole
// under the name the volume records. Otherwise the error is an errors.Join of one
// *ExtractError for each record that is not OutcomeExtracted or
// OutcomeNotApplicable, in walk order. With OnEntry, those records go to it and the
// error returned only counts them. Either way errors.Is(err,
// ErrExtractionIncomplete) reports that something was not extracted.
//
// One entry's failure never stops the extraction. It stops early only when ctx is
// cancelled, when dstdir cannot be created or opened, when the root directory
// cannot be read, or when OnEntry returns an error, which is returned unchanged. A
// cancelled extraction returns an error matching ctx.Err(), joined, without
// OnEntry, with the failures found before it. A nil ctx is ErrNilContext, and
// creates nothing.
//
// The limit of the guarantee: a process that can write into dstdir while the
// extraction runs can redirect an entry to another place inside dstdir, though
// never outside it.
func (e *ExFAT) ExtractAllFilesWithOptions(ctx context.Context, dstdir string, opts ExtractOptions) error {
	// Both are checked before anything is created, so that an extraction that was
	// never going to run leaves the destination as it was.
	if ctx == nil {
		return ErrNilContext
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(dstdir, extractDirPerm); err != nil {
		return err
	}
	root, err := os.OpenRoot(dstdir)
	if err != nil {
		return err
	}
	defer root.Close()

	x := &extraction{
		fs:           e,
		root:         root,
		opts:         opts,
		windowsRules: runtime.GOOS == "windows" || opts.PortableNames,
		stack:        []*extractDir{{path: "/", ok: true}},
	}
	err = e.walk(ctx, WalkOptions{OnSkip: x.skipped}, x.visit)
	if err == nil {
		err = x.closeBelow(-1)
	}
	return x.result(err)
}

// extraction is the state of one ExtractAllFilesWithOptions call.
type extraction struct {
	fs           *ExFAT
	root         *os.Root
	opts         ExtractOptions
	windowsRules bool

	// stack holds the directory each depth of the walk is in: the destination
	// itself at index 0, and the directory an entry at walk depth d sits in at
	// index d. The walk is pre-order, so an entry at depth d closes every
	// directory deeper than that.
	stack []*extractDir

	failures int
	errs     []error // the failures, kept only when OnEntry is not set
}

// extractDir is one directory the extraction is inside.
type extractDir struct {
	path  string // its walk path
	rel   string // where it was created, relative to the destination; "" for the destination
	entry Entry
	ok    bool // whether it exists on the host for its entries to go into
	// refusedAt is the walk path of the directory whose refusal took this one's
	// subtree with it - its own, or an ancestor's.
	refusedAt string
	// created is what was made in it, for verifyNames.
	created []createdEntry
}

type createdEntry struct {
	path, rel string
	entry     Entry
}

// visit is the walk callback. It decides one entry and records the outcome.
func (x *extraction) visit(path string, depth int, _ uint32, entry Entry) error {
	if err := x.closeBelow(depth); err != nil {
		return err
	}
	if depth >= len(x.stack) {
		// The walk is pre-order, so an entry's directory was visited before it. A
		// walk that broke that would put entries in the wrong place, so it stops
		// here rather than guessing.
		return fmt.Errorf("libxfat: extraction has no directory for %q at depth %d", path, depth)
	}
	parent := x.stack[depth]

	rec := ExtractRecord{Path: path, Entry: entry}
	switch {
	case !entry.IsDir() && (!entry.IsValid() || !entry.IsInUse()):
		rec.Outcome = OutcomeNotApplicable
	case !parent.ok:
		rec.Outcome = OutcomeRefused
		rec.Err = fmt.Errorf("%w: %q", ErrParentNotExtracted, parent.refusedAt)
	default:
		if err := checkExtractName(entry.Name(), x.windowsRules); err != nil {
			rec.Outcome, rec.Err = OutcomeRefused, err
			break
		}
		// Safe to join: the name is one component, neither "." nor "..".
		rel := filepath.Join(parent.rel, entry.Name())
		if entry.IsDir() {
			x.makeDir(&rec, rel)
		} else {
			x.writeFile(&rec, rel)
		}
	}

	if rec.HostPath != "" {
		parent.created = append(parent.created, createdEntry{path: path, rel: rec.HostPath, entry: entry})
	}
	if entry.IsDir() {
		dir := &extractDir{path: path, rel: rec.HostPath, entry: entry, ok: rec.Outcome == OutcomeExtracted}
		switch {
		case !parent.ok:
			dir.refusedAt = parent.refusedAt
		case !dir.ok:
			dir.refusedAt = path
		}
		x.stack = append(x.stack, dir)
	}
	if err := x.emit(rec); err != nil {
		return err
	}

	// The walk recognises the metadata it reports by name, so it does not descend a
	// real directory that happens to share one, and does not report that it did
	// not. Its contents would otherwise vanish from the extraction without a word.
	if entry.IsDir() && entry.EntryType() == EXFAT_DIRRECORD_FILEDIR && entry.IsSpecialFile() {
		return x.emit(ExtractRecord{
			Path: path, HostPath: rec.HostPath, Entry: entry, Outcome: OutcomeContentsNotWalked,
			Err: fmt.Errorf("%w: the walk does not descend a directory named %q, a name the library reserves for metadata",
				ErrDirectoryNotWalked, entry.Name()),
		})
	}
	return nil
}

// makeDir creates one directory. Mkdir, unlike MkdirAll, fails on anything already
// there: an existing directory, or a link to one, would put the entries where the
// volume did not.
func (x *extraction) makeDir(rec *ExtractRecord, rel string) {
	if err := x.root.Mkdir(rel, extractDirPerm); err != nil {
		rec.Outcome, rec.Err = OutcomeRefused, err
		return
	}
	rec.Outcome, rec.HostPath = OutcomeExtracted, rel
}

// writeFile creates one file and writes the entry's content into it.
func (x *extraction) writeFile(rec *ExtractRecord, rel string) {
	// Opened before the file is created, so that an entry with no readable content
	// leaves nothing behind, as ExtractEntryContent does.
	content, err := x.fs.OpenEntry(rec.Entry)
	if err != nil {
		rec.Outcome, rec.Err = OutcomeIncomplete, err
		return
	}
	dst, err := x.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, extractFilePerm)
	if err != nil {
		rec.Outcome, rec.Err = OutcomeRefused, err
		return
	}
	rec.HostPath = rel
	rec.Written, err = writeEntryContent(rec.Entry, content, dst)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		rec.Outcome, rec.Err = OutcomeIncomplete, err
		return
	}
	rec.Outcome = OutcomeExtracted
}

// skipped is the walk's OnSkip. A directory the walk did not deliver whole is a
// gap in the extraction, which an empty directory on disk would otherwise hide.
func (x *extraction) skipped(path string, entry Entry, reason SkipReason, err error) error {
	rec := ExtractRecord{Path: path, Entry: entry, Outcome: OutcomeContentsNotWalked, Skip: reason}
	switch {
	case reason == SkipEntrySetDropped:
		// Already says what was lost and wraps ErrEntrySetDropped.
		rec.Err = err
	case err != nil:
		rec.Err = fmt.Errorf("%w (%s): %w", ErrDirectoryNotWalked, reason, err)
	default:
		rec.Err = fmt.Errorf("%w (%s)", ErrDirectoryNotWalked, reason)
	}
	// The walk reports a skip straight after the directory it concerns, so that
	// directory is the innermost one open.
	if top := x.stack[len(x.stack)-1]; top.path == path {
		rec.HostPath = top.rel
	}
	return x.emit(rec)
}

// closeBelow finishes every open directory deeper than depth, innermost first,
// checking the names created in each. closeBelow(-1) finishes them all, the
// destination included.
func (x *extraction) closeBelow(depth int) error {
	for len(x.stack) > depth+1 {
		dir := x.stack[len(x.stack)-1]
		x.stack = x.stack[:len(x.stack)-1]
		if err := x.verifyNames(dir); err != nil {
			return err
		}
	}
	return nil
}

// verifyNames checks that the host lists everything created in dir under exactly
// the name it was created with. The name rules cannot predict a host that
// normalises Unicode, folds case on creation or maps characters it cannot store;
// this catches what they miss, after the fact, rather than leaving an extracted
// file under a name the volume never recorded.
func (x *extraction) verifyNames(dir *extractDir) error {
	if x.opts.SkipNameVerification || len(dir.created) == 0 {
		return nil
	}
	listed, listErr := x.listNames(dir.rel)
	for _, c := range dir.created {
		var cause error
		switch {
		case listErr != nil:
			cause = fmt.Errorf("%w: its directory could not be listed to confirm it: %w", ErrNameAltered, listErr)
		default:
			if _, ok := listed[c.entry.Name()]; ok {
				continue
			}
			cause = fmt.Errorf("%w: %q is not listed in its directory", ErrNameAltered, c.entry.Name())
		}
		if err := x.emit(ExtractRecord{
			Path: c.path, HostPath: c.rel, Entry: c.entry, Outcome: OutcomeNameAltered, Err: cause,
		}); err != nil {
			return err
		}
	}
	return nil
}

// listNames returns the names the host lists in the directory at rel.
func (x *extraction) listNames(rel string) (map[string]struct{}, error) {
	if rel == "" {
		rel = "."
	}
	dir, err := x.root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]struct{}, len(names))
	for _, name := range names {
		listed[name] = struct{}{}
	}
	return listed, nil
}

// emit hands rec to OnEntry, and keeps it for the joined error when there is no
// OnEntry and it is a failure.
func (x *extraction) emit(rec ExtractRecord) error {
	if rec.Outcome != OutcomeExtracted && rec.Outcome != OutcomeNotApplicable {
		x.failures++
		if x.opts.OnEntry == nil {
			x.errs = append(x.errs, &ExtractError{
				Path: rec.Path, HostPath: rec.HostPath, Entry: rec.Entry, Outcome: rec.Outcome, Err: rec.Err,
			})
		}
	}
	if x.opts.OnEntry != nil {
		return x.opts.OnEntry(rec)
	}
	return nil
}

// result is what the extraction returns, given the error that ended it, if any.
func (x *extraction) result(err error) error {
	if x.opts.OnEntry != nil {
		if err != nil {
			return err
		}
		if x.failures > 0 {
			return fmt.Errorf("%w: failures reported to OnEntry: %d", ErrExtractionIncomplete, x.failures)
		}
		return nil
	}
	if len(x.errs) == 0 {
		return err
	}
	// Without OnEntry the failures exist nowhere else, so an extraction cut short
	// still returns those it had found.
	if err != nil {
		return errors.Join(append([]error{err}, x.errs...)...)
	}
	return errors.Join(x.errs...)
}

// writeEntryContent copies an opened entry's content to dst and returns how many
// bytes it wrote. A chain that ends early is reported after the bytes that were
// located have been written, not instead of writing them: they are evidence, and
// the error says they are not the whole of what the entry claims.
func writeEntryContent(entry Entry, content *File, dst io.Writer) (int64, error) {
	if entry.dataLen == 0 {
		return 0, nil
	}
	written, err := content.WriteTo(dst)
	if err != nil {
		return written, err
	}
	if located, err := content.Located(); err == nil && located < content.Size() {
		return written, fmt.Errorf("%w: %d of %d bytes recoverable for %q",
			ErrTruncatedChain, located, content.Size(), entry.Name())
	}
	return written, nil
}
