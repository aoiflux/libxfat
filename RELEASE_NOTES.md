# libxfat v1.5.0

Released 2026-12-21.

```sh
go get github.com/aoiflux/libxfat@v1.5.0
```

This release closes two kinds of silent loss. A walk could step over part of a
damaged volume and still return nil. `ExtractAllFiles` could lose, overwrite or
misplace evidence and still return nil: that is
[issue #2](https://github.com/aoiflux/libxfat/issues/2), now fixed. A forensic
tool reads nil as "everything is here", so in both cases the missing part was
invisible. Each case is now refused or reported.

## Breaking change: `ExtractEntryContent` refuses an existing path

`ExtractEntryContent(entry, dstpath)` used `os.Create`. It truncated a file
already at `dstpath`, and followed a symbolic link there to write wherever it
pointed. It now creates the file only if nothing is at `dstpath`, and otherwise
fails with an error matching `fs.ErrExist`. A dangling link or a hard link
counts as something there. A caller that overwrote on purpose must remove the
file first:

```go
if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
	return err
}
err := volume.ExtractEntryContent(entry, dst)
```

It also returns a failure to close the file, which can mean the content never
reached the disk. The name is not checked, because the caller chose the path.

## Compatibility

- **Additive API, three changed defaults.** Nothing was removed, renamed or
  re-signatured. New: `ExtractAllFilesWithOptions`, `ExtractOptions`,
  `ExtractRecord`, `ExtractOutcome` with six constants, `ExtractError`,
  `SkipError`, `SkipEntrySetDropped`, and seven error values. Three defaults
  changed because the old behaviour was the bug: `ExtractEntryContent` (above),
  `ExtractAllFiles` (see the next section) and `StopOnReadError` (see Walks).
- **More entries on a healthy volume, never fewer.** A walk of a healthy volume
  reports what it did before, plus two kinds of entry it used to lose: a file
  whose entry set carries a vendor extension record (XFAT-4), and anything named
  like one of the library's metadata entries, such as a real directory called
  `$BitMap` (XFAT-7).
- **Report schema unchanged.** `schema_version` stays `1`, and `library_version`
  reads `v1.5.0`.
- **Go 1.25 is still the minimum.** CI now runs vet and the tests on Linux,
  Windows and macOS, with Go 1.25 and the latest Go.

## Fixed: extraction lost, overwrote and misplaced evidence (issue #2)

Every case in the issue returned nil on v1.4.2. Re-run with the issue's own
images and program:

| # | Case | v1.4.2 | v1.5.0 |
|---|---|---|---|
| 1 | A file named `NUL` (Windows) | written to the null device | refused: a Windows device name |
| 2 | `space` and `space ` (Windows) | the second overwrote the first | `space ` refused; `space` keeps its own bytes |
| 3 | A file already at a target path | overwritten | refused with `fs.ErrExist`; left as it was |
| 4 | `a:b` (Windows) | hidden in an alternate data stream of `a` | refused: exFAT does not allow `:` |
| 5 | A symbolic link to a directory inside `dstdir` | wrote outside `dstdir` | refused; nothing written outside |
| 6 | A symbolic link to a file inside `dstdir` | truncated the link's target | refused; the target is untouched |

The rest of the issue is fixed too. Every failure is returned, not only the
first. A directory that cannot be created no longer stops the extraction. A
refused name wraps `ErrNameRefused` instead of `ErrOutOfBounds`. A directory
named `..` no longer puts its contents at the top of the destination. Thanks to
the reporter for the detailed reproductions.

**The contract.** `ExtractAllFiles` writes nothing outside `dstdir`. It
overwrites, follows and reuses nothing already there. It refuses a name the host
would mishandle rather than renaming it, because the name is evidence. A nil
error means every entry the walk reached was written whole under the name the
volume records. Otherwise the error is an `errors.Join` of one `*ExtractError`
per entry that was not, each matching `ErrExtractionIncomplete`. One failure
never stops the rest. A directory the walk could not read whole is reported as
`OutcomeContentsNotWalked`, where before it became an empty folder.

**Names it refuses:**

| Name | Refused on |
|---|---|
| Empty, `.` or `..` | every host |
| Holding a control character (U+0000 to U+001F) or any of `" * / : < > ? \ \|` | every host: exFAT forbids them |
| Ending in a dot or a space | Windows, or any host with `PortableNames` |
| A device name, with or without an extension: `CON`, `PRN`, `AUX`, `NUL`, `COM0`-`COM9`, `LPT0`-`LPT9`, the superscript-digit ports, `CONIN$`, `CONOUT$` | Windows, or any host with `PortableNames` |

A refused directory's whole subtree is refused with `ErrParentNotExtracted`. Two
names the host cannot hold apart, such as `A` and `a` on a host that ignores
case, are extracted once under the first, and the second is refused with
`fs.ErrExist`. To recover a refused entry's content, write it with
`ExtractEntryContent` to a path you choose.

**An audit trail.** `ExtractAllFilesWithOptions` takes `ExtractOptions`:

```go
err := volume.ExtractAllFilesWithOptions(ctx, dst, libxfat.ExtractOptions{
	PortableNames: true, // for an NTFS or exFAT mount, or /mnt/c under WSL
	OnEntry: func(r libxfat.ExtractRecord) error {
		if r.Err != nil {
			log.Printf("%s %s: %v", r.Outcome, r.Path, r.Err)
		}
		return nil
	},
})
```

`OnEntry` receives one record per entry the walk reaches:

- `OutcomeExtracted`
- `OutcomeIncomplete`: a damaged file, written as far as it could be located.
- `OutcomeRefused`
- `OutcomeNotApplicable`: the `$BitMap` and `$UpCase` streams.

Two kinds of extra record can follow for the same path:

- `OutcomeContentsNotWalked`: a directory the walk did not deliver whole.
- `OutcomeNameAltered`: an entry the host does not list under the name it was
  given, for example after Unicode normalisation. `SkipNameVerification` turns
  this check off.

With `OnEntry` set, failures go to it alone and the returned error only counts
them, so memory stays flat on a large volume.

One limit: a process that can write into `dstdir` while extraction runs can
redirect an entry to another place inside `dstdir`, though never outside it.

## Walks no longer lose part of a volume in silence

**The contract.** With `StopOnReadError` set, a walk either delivers every live
entry it reaches, or returns a `*SkipError` naming the first one it could not
deliver. `errors.Is(err, ErrWalkIncomplete)` holds, and the error unwraps to the
cause. A revisit, a `MaxDepth` you chose, and the loss of a deleted directory's
contents are reported but do not stop it. Without `StopOnReadError`, `OnSkip` is
called exactly once for every omission, with the path, the entry, a typed reason
and the cause as an error value.

**What changes for `StopOnReadError` users.** It used to stop only at an
unreadable directory, and returned the read's own error. Now it also stops at:

- a live directory read only in part
- one with a blank name
- one pointing outside the cluster heap
- one on the library's own depth ceiling
- an entry set that could not be assembled

The read's error now comes inside a `*SkipError`, so a check such as
`errors.Is(err, ErrBadCluster)` still works. To keep the old behaviour, leave
`StopOnReadError` unset and refuse what you choose from `OnSkip`.

**Fixed:**

- **Entry sets the parser abandoned vanished** (XFAT-1, XFAT-3). The causes were:
  - a bad stream extension
  - a checksum that `RejectChecksumMismatch` refused
  - a SecondaryCount outside 1..18
  - a set cut off before its last record
  - a record of the wrong allocation state

  Each is now reported as `SkipEntrySetDropped`, with an error that wraps
  `ErrEntrySetDropped` and says why.
- **A file whose entry set carries a vendor extension record was missing from
  healthy volumes** (XFAT-4). It now appears.
- **A directory whose last cluster straddled the end of a truncated image lost
  every child** (XFAT-2). It is now `SkipPartialRead`, and every whole record
  before the cut is delivered.
- **A directory whose FAT chain ended before its recorded length passed as
  complete** (XFAT-5). It is now `SkipPartialRead`, with an error wrapping
  `ErrTruncatedChain`.
- **`StopOnReadError` let a partial read, a blank name, a cluster outside the
  heap and the depth ceiling through, and returned nil** (XFAT-6). See above.
- **A real file or directory named like a metadata entry was taken for one**
  (XFAT-7). This covers `$BitMap`, `$UpCase`, `$Volume GUID`, `$TexFAT`, `$ACT`,
  `$MBR`, `$FAT1`, `$FAT2` and `$OrphanFiles`. A directory with one of these
  names was never entered and `OnSkip` was not called, even under
  `StopOnReadError`. `ReadDir` listed it as empty, and `OpenEntry` refused some
  such files. The library now tells its own entries apart by record type, not by
  name.

### For tools that compare two walks

| | |
|---|---|
| Strict option | `WalkOptions.StopOnReadError` |
| Strict failure | `*libxfat.SkipError{Path, Entry, Reason, Err}`; `errors.Is(err, libxfat.ErrWalkIncomplete)` |
| Callback | `WalkOptions.OnSkip func(path string, e Entry, reason SkipReason, err error) error` |
| Reasons | `SkipReadError`, `SkipDepthLimit`, `SkipRevisit` (never stops a strict walk), `SkipInvalidCluster`, `SkipDeletedUnrecoverable`, `SkipPartialRead`, `SkipEntrySetDropped` (new) |
| Entries delivered despite the skip | `SkipPartialRead`: the children read before the cut. `SkipEntrySetDropped`: everything except that set. Every other reason: none of the directory's children. |
| Identity | `(*ExFAT).FileID(entry)` to match an entry across two states of a volume; `Entry.FirstCluster`, `ParentFirstCluster`, `EntrySlotIndex` and `EntrySetOffset` to locate it |
| Minimum version | `github.com/aoiflux/libxfat v1.5.0` |

Key entries by identity, not by path. A real `$OrphanFiles` directory in the
root shares the path `/$OrphanFiles` with the library's synthetic one, and
`EntryType()` tells them apart: 0xFF is the library's own.

## Not changed

- `ReadDir`, `ReadRootDir` and `RecoverDeletedEntries` return what they did
  before, apart from the directories XFAT-7 fixes, and do not report dropped
  sets. `ReadDir` still fails a directory whose last cluster straddles the end
  of the image.
- `Report` and `ReportDeep` do not report skips.
- Extraction still writes the synthetic `$MBR`, `$FAT1` and `$FAT2` as files and
  `$OrphanFiles` as an empty folder, with the same permissions as before. On a
  volume with a real `$OrphanFiles` in its root, the real one is extracted and
  the synthetic one is reported as refused. `ExtractAllFiles` therefore returns
  an error for that volume, though nothing on it was lost.

## More

See [CHANGELOG.md](CHANGELOG.md) for each change in full, and for earlier
releases.
