# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

To be released as v1.5.0. It closes two kinds of silent loss: walks that stepped
over part of a damaged volume and returned nil, and extraction that lost,
overwrote or misplaced evidence and returned nil (issue #2). The Go API is
additive: nothing was removed, renamed or re-signatured. Three defaults changed
because they were the bug, and are listed under Changed. `ExtractEntryContent`
now refuses a path that already exists instead of truncating it, which breaks a
caller that relied on overwriting. `ExtractAllFiles` refuses what it used to
write through and returns every failure, not the first. `StopOnReadError` now
stops at every omission of live data, not only at an unreadable directory. A
walk of a healthy volume reports what it did before, with two exceptions, listed
under Fixed: a file whose entry set carries a vendor extension record now
appears, and so does everything inside a real directory named like one of the
library's metadata entries. The report schema is unchanged.

**The extraction contract.** `ExtractAllFiles` writes nothing outside `dstdir`.
It overwrites, follows and reuses nothing already there. It refuses a name the
host would mishandle rather than renaming it. A nil error means every entry the
walk reached was written whole under the name the volume records. Otherwise
every entry that was not is reported with its path and the reason, and one
failure never stops the rest.

**The walk contract.** With `StopOnReadError` set, a walk either delivers every
live entry it reaches, or returns a `*SkipError` naming the first one it could
not deliver; `errors.Is(err, ErrWalkIncomplete)` holds, and the error unwraps to
the cause. A revisit, a `MaxDepth` the caller chose, and the loss of a deleted
directory's contents are reported but do not stop it. Without it, `OnSkip` is
called exactly once for every omission - a directory not entered, a listing cut
short, an entry set that would not parse - with the path, the entry's identity,
a typed `SkipReason` and the cause as an error value. `SkipPartialRead` delivers
the children read before the cut, `SkipEntrySetDropped` withholds only the set
itself, and every other reason delivers none of the directory's children.
`OnSkip` belongs to one walk, so concurrent walks never see each other's skips,
and an error it returns stops the walk and is returned unchanged.

### Added

- **`SkipEntrySetDropped`** (`"entry-set-dropped"`), a seventh `SkipReason`: a
  live file entry set in a directory the walk read could not be assembled into
  an entry, so the walk callback never received it. The path is the containing
  directory's, `/` for the root, because the set's own name may be partial or
  missing. The entry carries the set's address (`ParentFirstCluster`,
  `EntrySlotIndex`, `EntrySetOffset`) and whatever was read of its name, cluster
  and length. The error wraps `ErrEntrySetDropped` and says why. A directory's
  dropped sets are reported after its own callback and before its children, and
  the root's before the first root entry. A deleted set that does not reassemble
  is ordinary residue of deletion and is not reported.
- **`SkipError`**, what a `StopOnReadError` walk returns instead of skipping live
  data: `Path`, `Entry`, `Reason` and `Err`, the arguments `OnSkip` would have
  received. It matches **`ErrWalkIncomplete`** and unwraps to `Err`, so a check
  such as `errors.Is(err, ErrBadCluster)` keeps working.
- **`ErrEntrySetDropped`** and **`ErrWalkIncomplete`**.
- **`ExtractAllFilesWithOptions`** and **`ExtractOptions`**. `PortableNames`
  applies the Windows name rules on any host, for extraction onto an NTFS mount
  or `/mnt/c` under WSL. `SkipNameVerification` turns off the check that the host
  lists every entry under the name it was created with. `OnEntry` receives one
  **`ExtractRecord`** for every entry the walk reaches. A record gives the
  evidence path, the `HostPath` written, an **`ExtractOutcome`**, the bytes
  written and the error. Each entry gets one of `OutcomeExtracted`,
  `OutcomeIncomplete`, `OutcomeRefused` or `OutcomeNotApplicable`.
  `OutcomeContentsNotWalked` and `OutcomeNameAltered` are supplementary records.
  With `OnEntry` set, failures go to it alone, and the error returned counts
  them.
- **`ExtractError`**, one entry not extracted whole, as `ExtractAllFiles` joins
  them. It matches **`ErrExtractionIncomplete`** and unwraps to its cause.
- **`ErrNameRefused`**, **`ErrParentNotExtracted`**, **`ErrDirectoryNotWalked`**
  and **`ErrNameAltered`**, the causes extraction reports.

### Changed

- **`ExtractEntryContent` refuses a path that already exists** (issue #2). A
  file, a symbolic link, even a dangling one, or a hard link at `dstpath` is left
  as it is, and the call fails with an error matching `fs.ErrExist`. It used to
  truncate the file, or follow the link and write wherever it led. A caller that
  overwrote on purpose must now remove the file first. A failure to close the
  file, which can mean the content never reached the disk, is now returned
  rather than dropped.
- **`ExtractAllFiles` returns every failure, not the first** (issue #2). The
  error is an `errors.Join` of one `*ExtractError` per entry not extracted whole,
  each matching `ErrExtractionIncomplete`. An entry it cannot create no longer
  stops the extraction: a failed directory creation used to abort it. A name it
  refuses now wraps `ErrNameRefused` instead of `ErrOutOfBounds`.
- **`ExtractAllFiles` refuses what it used to write through** (issue #2).
  Anything already at a target path is refused with `fs.ErrExist`, so a second
  extraction into the same directory writes nothing and reports every entry.
  Names exFAT forbids are refused on every host: those holding a control
  character or any of `" * / : < > ? \ |`, and also `.` and `..`. On Windows, or
  anywhere with `PortableNames`, a name ending in a dot or a space and a device
  name such as `NUL`, `COM1` or `nul .txt` are refused too. A refused directory's
  whole subtree is refused with `ErrParentNotExtracted`. `ExtractEntryContent`
  writes a refused entry to a path the caller chooses.
- **`ExtractAllFiles` reports a directory the walk did not deliver whole**. It is
  `OutcomeContentsNotWalked`, carrying the walk's `SkipReason`, so a volume with
  an unreadable or truncated directory no longer extracts with a nil error.

- **`StopOnReadError` refuses every omission of live data** (XFAT-6). It used to
  stop only at an unreadable directory. A live directory read only in part, one
  whose name is blank, one naming a cluster outside the heap, one on the
  library's own depth ceiling, and a dropped entry set all passed, and with
  `OnSkip` unset the walk returned nil. Each now stops it. `SkipRevisit`,
  `SkipDeletedUnrecoverable`, `SkipDepthLimit` under a `MaxDepth` the caller set,
  and a deleted directory's partial read or missing cluster still do not. An
  unreadable directory, live or deleted, stops it as before, but the error is now
  a `*SkipError` wrapping the read's error rather than the read's error itself.
  To keep the old behaviour, leave `StopOnReadError` unset and refuse what you
  choose from `OnSkip`.

### Fixed

- **A live entry set with a bad stream extension vanished** (XFAT-1). A stream
  extension naming a first cluster outside the heap, or a length larger than the
  heap, left the set without a stream, and the parser discarded it. With
  `Strict` and `RejectChecksumMismatch`, a set whose checksum did not verify was
  withheld the same way. Neither reached the walk callback or `OnSkip`, so a
  tool comparing two states of a volume read the file as deleted. Each is now
  reported as `SkipEntrySetDropped`; the checksum case's error also matches
  `ErrNameChecksumMismatch`.
- **Other abandoned entry sets vanished the same way** (XFAT-3). These were a
  primary whose SecondaryCount is outside 1..18; a set cut off by the next
  primary, by the end-of-directory record or by the end of the directory's
  data; and a set holding a secondary record of the wrong allocation state.
  Each is now reported as `SkipEntrySetDropped`. A refused primary's own
  secondaries could also be spliced onto an earlier unfinished set, giving it
  another file's name; they no longer can.
- **A file whose entry set carries a vendor record was lost on a healthy
  volume** (XFAT-4). The specification counts vendor extension and vendor
  allocation records, like every benign secondary, in SecondaryCount and in the
  set checksum. The parser counted only the stream and name records, so such a
  set never completed. Every secondary now counts. A critical secondary the
  library does not recognise drops the set, with a reason, as the specification
  requires.
- **A directory whose last cluster straddled the end of a truncated image lost
  every child** (XFAT-2). A cut on a cluster boundary was already
  `SkipPartialRead` with the children read before it. A cut inside the last
  cluster failed the read and discarded the earlier clusters too, as
  `SkipReadError`. It is now `SkipPartialRead` with an error wrapping
  `io.ErrUnexpectedEOF`, and every whole record before the cut is delivered; a
  torn final record is never taken for the end-of-directory record. A deleted
  directory being descended, which lost everything to either kind of cut, is
  treated the same way. The same change reaches the `$BitMap` and `$UpCase`
  streams, which are read only to their recorded length: when the image ends
  inside such a stream's last cluster but after its last byte, the stream is now
  read, where before the missing slack failed it with `io.ErrUnexpectedEOF`.
- **A directory whose FAT chain ended before its recorded length passed as
  complete** (XFAT-5). It is now `SkipPartialRead` with an error wrapping
  `ErrTruncatedChain`. A contiguous directory is read by its length and cannot be
  cut short this way.
- **A real file or directory named like a metadata entry was taken for one**
  (XFAT-7). The library told its own entries apart by name, and exFAT reserves
  none of those names. An entry set called `$BitMap`, `$UpCase`, `$Volume GUID`,
  `$TexFAT`, `$ACT`, `$MBR`, `$FAT1`, `$FAT2` or `$OrphanFiles` was therefore
  treated as metadata, on a healthy volume as much as on a crafted one. A walk
  delivered such a directory but never entered it and did not call `OnSkip`,
  even under `StopOnReadError`, and `ReadDir` listed it as empty. `OpenEntry`
  refused a file called `$Volume GUID`, `$TexFAT` or `$ACT` as invalid.
  `ContiguousFiles` left out those three and `$BitMap` and `$UpCase`.
  `RecordedNameHash` and `VerifyNameHash` said none of the nine had a hash, and
  `Report` listed them as metadata or virtual. `IsSpecialFile`, `IsVirtualEntry`
  and `IsBitmapUpcase` now go by record type, so such an entry is an ordinary
  file or directory everywhere. A real `$OrphanFiles` in the root shares the path
  `/$OrphanFiles` with the synthetic one, and `EntryType` tells them apart.
  Extraction creates the real one and reports the synthetic one as refused with
  `fs.ErrExist`.
- **`ExtractAllFiles` lost, overwrote and misplaced evidence and returned nil**
  (issue #2). On Windows, a file named `NUL` was written to the null device. Of
  `space` and `space `, Win32 stripped the second name, so it overwrote the
  first. `a:b` became an alternate data stream of a file named `a`. On every
  host, a second run overwrote every file. A symbolic link to a directory inside
  `dstdir` took the writes outside it, and a link to a file truncated the file
  it pointed at. A directory named `..` put its contents at the top of the
  destination, and a name holding a `/` was split into directories. Each case is
  now refused and reported. Every path is resolved through an `os.Root` opened on
  `dstdir`. Paths are built from the volume's own names by their depth in the
  walk, never by splitting a composed path. Directories are created with `Mkdir`
  and files with `O_EXCL`, so nothing that exists is ever reused. Thanks to the
  reporter of issue #2 for the reproductions.
- **A directory the walk could not read was extracted as an empty one, with a
  nil error** (issue #2). `ExtractAllFiles` set no `OnSkip`, so an unreadable,
  cut-short, cross-linked or depth-capped directory looked empty on disk. It is
  now reported as `OutcomeContentsNotWalked`. So is an entry set the walk
  dropped.
- **A damaged file's failure hid the next one's** (issue #2). Only the first
  failure was returned. Each damaged file is now reported, and each is still
  written as far as it could be located.

Not changed: `ReadDir`, `ReadRootDir` and `RecoverDeletedEntries` return what
they did before, apart from the directories XFAT-7 fixes, and do not report
dropped sets; `ReadDir` still fails a directory whose last cluster straddles the
end of the image with `io.ErrUnexpectedEOF`. `Report` and `ReportDeep` do not
surface skips. A sweep with `IncludeRecovered` whose `$BitMap` data, not only
its cluster, runs past the end of the image still fails. Extraction keeps
writing the synthetic `$MBR`, `$FAT1` and `$FAT2` as files and `$OrphanFiles` as
an empty directory, with the same permissions as before.

## [1.4.2] - 2026-11-09

A fix release. The Go API and the report schema are unchanged.

### Fixed

- **Names of 241 to 255 code units were lost.** Such a name needs 17 name
  records, so with the stream extension its file entry set has a
  SecondaryCount of 18, the most the specification allows. The file entry
  check refused anything over 17, so the entry was silently left out of
  `ReadDir`, `Walk`, `RecoverDeletedEntries` and the report. That covered live
  and deleted entries alike. Sets of up to 18 secondaries are now accepted
  (#1, donran).

## [1.4.1] - 2026-10-29

The Go API is additive: two options, two types and six constants are new, and
nothing was removed, renamed or re-signatured. A walk without the new options
reports what it did before, with one exception, listed under Fixed: a walk that
includes deleted records now reports a live subtree it used to lose. The default
walk, `Walk` and `Report` are unchanged. The report schema is unchanged.

### Added

- **`WalkOptions.OnSkip`** (XFAT-U1) is called for every directory a walk
  reported but did not descend into, with a `SkipReason` and, for a failed read,
  the underlying error. Until now the only signal was the absence of children,
  which is what an empty directory looks like too, so whole subtrees were lost
  in silence. There are five reasons, with the names and values of the sibling
  `libfat`:
  - `SkipReadError` - the contents could not be read.
  - `SkipDepthLimit` - the directory sits on `MaxDepth`.
  - `SkipRevisit` - a cycle or cross-link: its first cluster was already walked.
  - `SkipInvalidCluster` - its first cluster is outside the heap, so nothing was
    read. The parser already drops such a record when it claims data, so this
    is a zero-length directory record.
  - `SkipDeletedUnrecoverable` - `DescendDeletedDirectories` was set, but the
    bitmap says the deleted directory's first cluster is in use again.
- `OnSkip` is called only for the entry the walk callback was handed immediately
  before, and at most once for each. Nothing is reported for a file, a metadata
  or synthetic entry, a record `IncludeDeleted` left out, or a deleted directory
  left alone because `DescendDeletedDirectories` is off. An error it returns
  stops the walk and is returned unchanged. With `StopOnReadError` set, an
  unreadable directory aborts the walk as before, and `OnSkip` is not called.
- A live directory whose name is only spaces is reported as `SkipReadError`,
  with an error wrapping `ErrInvalidEntry`. `ReadDir` declines such a directory
  and returns nothing and no error, so a walk took it for an empty one. It still
  never aborts a walk, `StopOnReadError` or not, because `ReadDir` has never
  called it a failure.
- **`SkipPartialRead`**, a sixth reason, exFAT's own, is reported for a directory
  the walk did descend into but could read only part of. The children that were
  read are still reported, after it, and the error says what cut the read short.
  A live directory that runs off the end of a truncated image before its
  end-of-directory record arrives with the EOF. One whose records had already
  ended loses nothing and is not reported. A deleted directory whose NoFatChain
  range reaches a cluster the bitmap says is in use again arrives with an error
  wrapping `ErrDeletedEntry`. Both cases used to look like a complete directory.
  Like the blank-name case, it never aborts a walk. libfat has no equivalent: a
  FAT directory is read whole or fails.
- **`WalkOptions.OnRecoveredScan`** is called once with a `*RecoveredScanResult`
  when `IncludeRecovered` is set, before any carved entry is reported.
  `ClustersSwept` counts the unallocated clusters read. `ClustersUnclassified`
  counts the heap clusters the allocation bitmap could not answer for, because
  the image ends inside the `$BitMap` stream. `Truncated` is set when there are
  any. Such a sweep used to return nil with no sign that part of the heap was
  never looked at. An error the callback returns stops the walk, and no carved
  entry is reported. The shape follows libfat's `OnOrphanScan`.

### Fixed

- **A walk including deleted records could lose a live directory's whole
  subtree** (XFAT-U2). A deleted directory claimed its first cluster in the
  walk's cycle guard before any attempt to read it. It did so even when it was
  never descended: `DescendDeletedDirectories` was off, or the bitmap said the
  cluster was in use again. A live directory that had since taken that cluster
  was then treated as already walked. That is the ordinary result of removing
  one directory and creating another: the new record lands after the stale one
  and gets the freed cluster. A deleted directory now claims its cluster only
  once it is descended into, so cycles of deleted records are still stopped.
  `ReportDeep` is affected the same way and now includes the rows it was
  missing. A walk without `IncludeDeleted` never saw deleted records and is
  unchanged.
- The README listed and linked a `RELEASE_NOTES.md` that did not exist. It now
  exists and describes the current release; this file remains the full record.

## [1.4.0] - 2026-09-16

The Go API is additive: no exported symbol was removed, renamed or
re-signatured, and no JSON key was removed or renamed. Reports gain three keys
and every extent gains one, which a consumer that ignores unknown keys is
unaffected by. The module path is unchanged and stays at v1.

The one theoretical source of friction is that `Range` gains a field, so an
unkeyed composite literal - `Range{a, b, c, d, e}` - no longer compiles. A keyed
literal, which is what any code outside this package should have been using,
is unaffected.

### Added

- **File-relative offsets on runs.** `Range.FileOffset` (`file_offset`) is where
  a run begins in the file's own byte space, so mapping a changed image range
  back to a position inside the file no longer requires the caller to accumulate
  lengths. Deriving it by hand is only correct if you know no run is ever elided
  - true on exFAT, not true in general - and getting it wrong yields a plausible
  wrong answer rather than an error, which is the failure this field removes.
  `Coalesce` renumbers the runs it returns.
- The field is placed and named to match the sibling `libfat`, whose `Range` is
  again identical to this one field for field. The two libraries agreeing is
  worth more than either being marginally different.
- `SlackRange` reports the entry's recorded data length as its `FileOffset`,
  slack being what follows the last byte of content, and `UnwrittenRanges`
  numbers its parts from `ValidDataLength`. Both are stated in the field's
  documentation, since neither is a position inside the file.
- `Range`'s documentation now states its semantics in full, as the list of
  questions an adapter author would otherwise answer by reading the
  implementation: offsets are image-absolute and include `Source.Base`, `Length`
  excludes cluster slack, holes do not occur, the `ValidDataLength` boundary does
  not split a run, adjacent runs are coalesced, and the slice is in file order,
  sorted by `FileOffset` and gap-free.
- **Report schema version and provenance.** `ExFATReport` gains `SchemaVersion`
  (`schema_version`, currently `1`, exposed as the constant
  `ReportSchemaVersion`), `LibraryVersion` (`library_version`, the constant
  `LibraryVersion`) and `Generated` (`generated`). A forensic report is evidence
  and outlives the tool that produced it; without a schema version a consumer
  can neither pin what it understands nor detect a document written by a version
  it does not. `SchemaVersion` increments when a field is removed, renamed or
  changes meaning, never when one is added.
- `Generated` is wall-clock time and so the only field that differs between two
  reports of an unchanged volume. A consumer hashing a report to detect change
  must exclude it. It is unrelated to `ExFATMeta.Revision`, which is the volume's
  own on-disk format revision.

### Changed

- The report's `FileFragment.FileOffset` is now read from the `Range` rather than
  derived while converting, so the document and the API cannot disagree about
  where a run sits in the file. The emitted values are unchanged.

## [1.3.0] - 2026-09-14

The module path is unchanged: `github.com/aoiflux/libxfat`. This release renames
and removes exported API, so a consumer pinned to an earlier tag keeps working
and one upgrading has changes to make. The Changed and Removed sections below are
the whole list.

The release exists to make libxfat usable for two things it could not do before:
mapping a file to byte ranges without reading it, and reading file content without
writing it to disk. Most of the rest follows from removing what stood in the way.

### Fixed

- **A record in any subdirectory could repoint the volume's `$BitMap` or
  `$UpCase`.** The parse case for the `0x81` and `0x82` records ran for every
  directory, not just the root, and wrote its result onto state shared by the whole
  volume. So a `0x81` record anywhere on the volume redefined the allocation
  bitmap, and with it every answer `RecoverDeletedEntries` gives - which clusters
  it reads, and therefore what it reports as deleted. Per the specification these
  are root-directory records; only the root parse publishes them now.
  `validateAllocBitmapDentry` constrained the target to a plausible bitmap, so this
  was never arbitrary redirection, but it was enough to make the library carve
  deleted entries out of a region an image chose.

- **Copying an `ExFAT` value handed the same scratch buffer to two live users.**
  Two copies each released per-walk scratch at the same index of a shared array and
  then took back what each believed was its own. The constructors now return
  `*ExFAT`, and the struct carries a mutex, so `go vet` reports any copy.

- **`ClusterList` read the whole file to enumerate its clusters.** The chain walk
  read every cluster's data before handing it to a visitor that discarded it, so
  enumerating one file's clusters read that file, and enumerating a volume's read
  the volume. Chain walking now reads only the four-byte FAT entries, through a
  buffered window: 31.5us and 3 allocations per call down to 10.7us and 1 on a
  two-cluster file, and zero bytes of file data read at any size.

- **Extraction followed `..` in a name out of the destination directory.** A name
  on an exFAT volume is whatever its records say, including `..`, and joining one
  onto an output path climbed out of it. `ExtractAllFiles` now refuses a name that
  resolves outside the destination. The entry is still reported by `Walk`.

- `VolumeSerialNumber` was parsed as a four-byte slice into the boot-region parse
  buffer, keeping all twelve sectors of it alive to hold a number nothing read.

- **Chain walks read the FAT the volume says is live.** `ActiveFAT` reported which
  of a TexFAT volume's two tables the `VolumeFlags` select, while every chain walk
  read the first table regardless - a gap the accessor's own documentation admitted
  to rather than closed. On such a volume every chain libxfat reported came from the
  copy the volume had superseded. The flag is honoured only where a second FAT
  exists to select: a volume recording one FAT and an active index of 1 is
  malformed, and believing it would point every walk just past the FAT region, at
  the cluster heap, read as though it were a table of cluster numbers.
  `ActiveFatOffset` is the address that follows, and `ActiveFAT` still reports the
  index the volume recorded even where it cannot be acted on.

### Added

- **A JSON report.** `Report`, `ReportDeep`, `ReportWithOptions`,
  `ReportWithOptionsContext` and the four `WriteReport` forms, producing an
  `ExFATReport`: an `ExFATMeta` block for the volume and one `ExFATFile` row per
  entry, each carrying its identity, its extents as `FileFragment`s, and a
  `FragmentProvenance` saying how those extents were derived. `Summary`,
  `FilterFiles`, `FilesByType`, `DeletedFiles`, `RecoveredFiles`,
  `FragmentedFiles` and `AssumedFiles` read a report back. libxfat had no report
  type at all, so a consumer that does not link against the library had no way to
  receive any of this.

  Two encoding rules, both deliberately verbose. An identity scalar is never
  omitted when zero, because slot 0 is the first slot of every directory and an
  `entry_absolute_offset` of -1 is a positive statement that the record could not
  be located. A provenance flag is never omitted when false, because a missing
  `chain_walked` would leave a reader unable to tell "these extents did not come
  from a FAT walk" from "this version does not emit that field", and a hypothesis
  would become indistinguishable from a fact.

  `ReportDeep` searches more places and never weakens the evidence: it does not set
  `AssumeContiguous`, so no row carries a synthesised extent unless the caller asked
  for one. The meta block reports the recorded `PercentInUse` hint beside the count
  from the allocation bitmap, and `BitmapError` when the bitmap could not be read at
  all, so a zero count cannot be mistaken for an empty volume.

- **`Capabilities`.** What exFAT records, as opposed to what a volume happens to
  hold, as a value rather than as documentation. The negative answers are the
  point: no metadata-change time, no POSIX ownership, no extended attributes, no
  sparse allocation, and - the consequential one - no reusable file identity, so
  `StableFileIdentity` and `IdentityReuseCounter` are both false and a `FileID` is
  an address rather than an identity. Without this a consumer cannot distinguish
  "this format does not keep that" from "that was absent here", and reports a
  change that never happened. `SecondFAT` is the one field read from the volume in
  hand. The block is embedded in every report, so a stored document still says what
  its filesystem could record.

- **`Entry.AllocationPossible` and `Entry.SecondaryFlags`, and
  `FragmentResult.AllocationContradiction`.** Bit 0 of `GeneralSecondaryFlags` says
  whether a stream extension's `FirstCluster` and `DataLength` mean anything at all;
  the parser tested only bit 1, so a record naming a first cluster while declaring
  no allocation possible was read as though it agreed with itself. The extents are
  still located - a cluster number written into a record is a lead whether or not
  the flag beside it agrees - and the contradiction is now reported alongside them.
  `SecondaryFlags` quotes the byte whole, so a bit this library does not interpret
  still reaches a report, for the same reason `VolumeFlags` exists.

- **Extent mapping.** `Range`, `FragmentResult`, `FragmentOptions`,
  `FragmentOffsets`, `FragmentOffsetsWithOptions`, `IsFragmented`, `SlackRange`,
  `UnwrittenRanges`, `Coalesce`, `TotalLength`, `IsClusterAllocated`. Absolute byte
  offsets, coalesced into runs, with the provenance of the answer reported rather
  than assumed: `ChainWalked`, `NoFatChain`, `Assumed`, `Truncated`, `ChainBroken`,
  `LoopDetected`, `FirstClusterReallocated`, `ValidBytes`. Field names and JSON tags
  match the sibling FAT library, so one consumer adapter serves both.

  A degraded chain returns the runs it established plus flags, where the cluster API
  still returns an error. Errors at the cluster boundary, flags at the extent
  boundary, one engine behind both.

- **Content reading.** `OpenEntry`, `ReadEntry`, and `*File` with `Read`, `ReadAt`,
  `ReadAll`, `WriteTo`, `Seek`, `Reader`, `ReaderAt`, `SectionReader`, `Size`,
  `ValidSize`, `Fragments`, `Slack`, `Unwritten`. Reads clamp to the bytes actually
  located, never to the size the directory entry records.

- **`Walk` and `WalkWithOptions`.** One cancellable pre-order pass in disk order,
  with a cycle guard, a depth cap, composed paths and parent identity. `Entry` stays
  immutable - the path is a callback argument, not something written into the name.
  `WalkOptions` opts into deleted records, into the surviving children of a deleted
  directory, and into the free-space sweep, whose carvings are reported under
  `RecoveredPath`.

- **Entry identity.** `FileID`, `Entry.EntrySetOffset`, `Entry.ParentFirstCluster`,
  `Entry.EntrySlotIndex`. The slot index is logical, so it survives the parent
  directory being relocated where a byte offset does not. Documented as
  best-effort: a slot reused after a deletion carries its predecessor's identity
  exactly, and nothing on an exFAT volume distinguishes the two.

- **Volume identity and geometry**, all of it previously parsed and unreachable:
  `VolumeSerialNumber`, `FilesystemRevision`, `Base`, `PartitionOffset`,
  `VolumeSize`, `BytesPerSector`, `SectorsPerCluster`, `ClusterCount`,
  `RootDirCluster`, `ClusterHeapOffset`, `FatOffset`, `FatSize`, `FatCount`,
  `PercentInUse`.

- **`VolumeFlags` is parsed at all**, which it was not: `VolumeFlags`, `ActiveFAT`,
  `VolumeDirty`, `MediaFailure`. `VolumeDirty` is direct evidence that the volume
  was not cleanly unmounted, and a caveat on everything else it says.

- `RecoverDeletedEntriesContext`, and `ErrNilContext` / `ErrNilCallback`.

- New error sentinels `ErrTruncatedChain`, `ErrFragmented`, `ErrNoDataClusters`.
  `ErrInvalidCluster` and `ErrOutOfBounds` are reused where they already fit, so
  existing `errors.Is` checks continue to hold.

### Changed

- **`*ExFAT` is safe for concurrent use.** All directory-parse state moved off the
  handle into a parser created per parse, taking the struct from nineteen fields to
  three and a mutex. Two goroutines may read two directories, or two files, of one
  volume at once. A `*File` and the `io.ReadSeeker` from `File.Reader` hold cursors
  and remain single-goroutine; `File.ReaderAt` does not and is safe.

- **The library writes nothing to stdout.** `ShowAllEntriesInfo` and the
  entry-formatting helpers are gone; presentation belongs to the caller, and the
  `examples/` programs do their own. `ExtractAllFiles` no longer prints `Done!`.

- **`Entry.Name` no longer appends `" (deleted)"`.** The decoration made a name
  that could not be compared against the same file seen live, against another
  tool's output, or against an earlier reading of the same volume - and it landed
  in every path `Walk` composed. The library was already stripping the suffix back
  off internally to answer `HasNoName`, which is the tell: this was presentation
  living inside the parser, the same thing removing stdout addressed. `IsDeleted`
  is the flag to branch on, and a caller that wants the old rendering appends the
  string itself. The `DELETED` constant is gone with the behaviour.

- `examples/report` is a new example: the JSON document, or its counters with
  `-summary`, which prints the recorded fullness hint beside the count from the
  bitmap.

- `examples/list-all` classifies entries in the same five kinds a report row uses -
  region, virtual, metadata, directory, file - and marks a record whose
  `AllocationPossible` bit is clear. Its kind test previously matched special files
  before virtual ones, so `$MBR` and `$FAT1` were reported as metadata and the
  "virtual" label was unreachable.

- `Timestamps` carries JSON tags, so it can be embedded in a report row. A
  timestamp the volume does not record is omitted rather than written as a zero
  time; the offset-validity flags are always present, because they are provenance.

- `examples/list-all` is rebuilt on `WalkWithOptions` and reports each entry's
  `FileID`, replacing its own recursion and path composition. Its `-deleted` flag
  is the shortest demonstration of the deleted and recovered walk options.

- `ExtractAllFiles(rootEntries []Entry, dstdir string)` is now
  `ExtractAllFiles(ctx context.Context, dstdir string)`. It walks the tree itself,
  streams each file from its located extents, and reports the first damaged file
  after extracting everything else rather than stopping at it.

- `VolumeLabel() (string, error)` replaces `GetVolumeLabel() string`, and reads the
  root directory if that has not happened yet. The old form returned the empty
  string until something else happened to read the root, so the same call on the
  same volume gave two different answers depending on call order, and neither said
  it was incomplete.

- `ClusterOffset(cluster uint32) (uint64, error)` replaces
  `GetClusterOffset(cluster uint32) uint64`, and refuses a cluster the volume cannot
  address instead of returning an offset computed from it. For cluster 0 that offset
  landed in the FAT, or before the start of the volume.

- Accessors dropped their `Get` prefix and say what they return: `GetName` to
  `Name`, `GetRawName` to `RawName`, `GetSize` to `Size`, `GetValidDataSize` to
  `ValidDataSize`, `GetEntryCluster` to `FirstCluster`, `GetEntryType` to
  `EntryType`, `GetAttributes` to `Attributes`, `GetNameLength` to `NameLength`,
  `GetRegionOffset` to `RegionOffset`, `GetTimestamps` to `Timestamps`,
  `GetModifiedTime` / `GetCreatedTime` / `GetAccessedTime` to `ModifiedTime` /
  `CreatedTime` / `AccessedTime`, `GetClusterSize` to `ClusterSize`,
  `GetClusterList` to `ClusterList`, `GetAllocatedClusters` to `AllocatedClusters`,
  `GetFreeClusters` to `FreeClusters`, `GetAllEntries` to `AllEntries`.

- `DoesNotHaveFatChain` and `HasFatChain` collapse into one `IsContiguous`.
  **Check the sense when migrating**: `IsContiguous` is the old
  `DoesNotHaveFatChain`, so the old `HasFatChain` is `!IsContiguous`.

- `IsIndexable` becomes `IsContiguousFile` and `IsNotIndexable` is gone;
  `GetIndexableEntries` and `GetFullPathIndexableEntries` become `ContiguousFiles`
  and `ContiguousFilePaths`. The behaviour is unchanged, but the old names hid it:
  the filter excludes every entry with a FAT chain, which is to say every fragmented
  file on the volume. Use `Walk` to see the whole tree.

- `IsIndexed` becomes `IsInUse`, which is what it tests.

- `GetUsedSpace() string` becomes `PercentInUse() byte`. `GetDataLen` and
  `GetValidDataLen`, which returned formatted strings, are removed; formatting is
  the caller's.

- `Entry` grew from 104 to 112 bytes for the three identity fields. It is now
  exactly 112 bytes of fields with no padding, so any further field costs its own
  width and nothing more.

### Removed

- `ShowAllEntriesInfo`, and the unexported entry-formatting and size-humanising
  helpers behind it.
- `GetDataLen`, `GetValidDataLen`, `GetUsedSpace`, `GetVolumeLabel`,
  `GetClusterOffset`, `HasFatChain`, `IsNotIndexable`, `IsIndexed`.
- The `DELETED` constant, with the name decoration it existed for.
- `IMPROVEMENTS.md`, a historical summary whose remaining contents were either done
  or superseded, and the README section that recommended it as current.
- Dead internals: `Entry.readNameLen`, `ExFAT.clusterdata`, `readClusters`,
  `nextCluster`, and four write-only `VBR` fields including the misspelt
  `bitmcapCluster`.
