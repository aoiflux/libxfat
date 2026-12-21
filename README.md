# libxfat

libxfat is a Go library for reading exFAT filesystem images. It is aimed at
forensics and inspection workflows: opening an image, parsing the VBR, walking
directories, reading metadata, and extracting file contents.

The library is read-oriented. It does not create or modify exFAT volumes.

## Highlights

- Parse exFAT images from an `*os.File` or any `io.ReaderAt`, so the library can
  be layered directly over a decoded EWF/VHD device or a partition reader.
- Walk the whole tree in one cancellable pass, with paths, parent identity and a
  cycle guard — and no filter hiding fragmented files. `WalkOptions.OnSkip`
  reports everything a walk could not deliver - a directory not entered or read
  only in part, an entry set that would not parse - and why, and
  `StopOnReadError` makes a walk all or nothing.
- Map any file to absolute byte ranges without reading its content, with the
  provenance of every range reported rather than assumed.
- Read file content in memory through `io.ReaderAt`, `io.Reader` or
  `io.SectionReader`, clamped to the bytes actually located.
- Emit a JSON report of a whole volume: geometry, every entry with its identity,
  its extents, and the provenance of those extents.
- Say what the format itself can record, so a consumer can tell "exFAT keeps no
  such field" from "the field was empty here".
- Safe for concurrent use: one open volume, many goroutines.
- Extract the whole tree into one directory without writing outside it,
  overwriting what is there or following a link, and account for every entry:
  each one not extracted whole is reported with its path and the reason. The
  filesystem's own metadata streams and regions can be extracted too.
- Report full MACB timestamps in UTC, anchored by the exFAT UTC offset fields.
- Report volume statistics such as cluster size, used space, and allocation
  bitmap counts.
- Surface exFAT metadata entries such as `$BitMap`, `$UpCase`, `$Volume GUID`,
  `$TexFAT`, and `$ACT`.
- Add virtual metadata entries such as `$MBR`, `$FAT1`, and `$FAT2` to the root
  listing.
- Handle truncated and malformed images more defensively than the original
  implementation.

## Install

```sh
go get github.com/aoiflux/libxfat
```

```go
import "github.com/aoiflux/libxfat"
```

</div>
<br>

---

## Table of Contents

- [Table of Contents](#table-of-contents)
- [Overview](#overview)
- [Features](#features)
- [Project Structure](#project-structure)
  - [Project Index](#project-index)
- [Internal Parsing Notes](#internal-parsing-notes)
- [Getting Started](#getting-started)
  - [Prerequisites](#prerequisites)
  - [Installation](#installation)
- [Contributing](#contributing)
- [Cite Paper](#cite)
- [Read Paper](#paper)

---

## Overview

libxfat is a Go library offering a robust and efficient solution for parsing and
manipulating ExFAT filesystems. It provides comprehensive tools for extracting
data and accessing metadata.

**Why libxfat?**

This project simplifies ExFAT filesystem interaction for developers. The core
features include:

- **🟢 Robust ExFAT Parsing:** Handles both contiguous and chained cluster
  allocation schemes for reliable data extraction.
- **🔵 Comprehensive Metadata Access:** Easily retrieve file size, attributes,
  timestamps, and generate directory listings.
- **🟡 Efficient Data Extraction:** Optimized for speed and performance when
  working with large ExFAT volumes.
- **🔴 Clear Data Structures:** Well-defined structs (VBR, Entry) simplify ExFAT
  data manipulation and understanding.
- **🟣 Thorough Error Handling:** Includes integrity checks and robust error
  handling to prevent data loss.
- **🟠 Well-Documented Code:** Clean, well-commented code ensures easy
  integration and maintainability.

## Internal Parsing Notes

The internal parser architecture and zero-copy boundaries are documented in
[INTERNAL_PARSING.md](./INTERNAL_PARSING.md).

---

## Features

|    | Component         | Details                                                                                                                                                                                |
| :- | :---------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| ⚙️ | **Architecture**  | <ul><li>Pure Go implementation</li><li>Modular design with separate packages for different FAT functionalities</li></ul>                                                               |
| 🔩 | **Code Quality**  | <ul><li>Generally well-structured code</li><li>Uses descriptive variable and function names</li><li>Some areas could benefit from more comments</li></ul>                              |
| 📄 | **Documentation** | <ul><li>Limited documentation</li><li>Relies heavily on code comments for explanation</li><li>No formal API documentation</li></ul>                                                    |
| 🔌 | **Integrations**  | <ul><li>Designed to be easily integrated into other Go projects</li><li>No external library dependencies beyond Go's standard library</li></ul>                                        |
| 🧩 | **Modularity**    | <ul><li>Good modularity with distinct packages for file system operations, directory handling, etc.</li><li>Facilitates independent testing and maintainability</li></ul>              |
| ⚡️ | **Performance**   | <ul><li>Performance not explicitly optimized in the code</li><li>Further analysis required to determine performance characteristics</li></ul>                                          |
| 🛡️ | **Security**      | <ul><li>No explicit security measures implemented (e.g., input validation)</li><li>Security considerations need to be addressed for production use</li></ul>                           |
| 📦 | **Dependencies**  | <ul><li>Only relies on the Go standard library</li><li>No external dependencies, reducing complexity and potential conflicts</li></ul>                                                 |
| 🚀 | **Scalability**   | <ul><li>Scalability depends on the application using the library</li><li>The library itself is not inherently limited in scalability</li><li>Tested with datasets up to 1TiB</li></ul> |

---

## Project Structure

```sh
└── libxfat/
    ├── README.md
    ├── CHANGELOG.md
    ├── RELEASE_NOTES.md # what is new in the current release
    ├── xfat.go          # package docs, Source, constructors
    ├── chain.go         # the topology-only FAT walk
    ├── cluster.go       # cluster traversal and content reads
    ├── const.go
    ├── context.go       # cancellation pacing
    ├── dir.go           # directory parsing entry points, extraction
    ├── dir_record.go
    ├── entry.go
    ├── extent_reader.go # io.ReaderAt over a file's located ranges
    ├── extract.go       # ExtractAllFilesWithOptions and its records
    ├── extractname.go   # the names extraction refuses, and why
    ├── file.go          # OpenEntry and *File
    ├── fragment.go      # Range, FragmentResult, the extent API
    ├── identity.go      # FileID and entry addressing
    ├── parser.go        # per-parse directory parser state
    ├── reader.go
    ├── struct.go
    ├── timestamp.go
    ├── upcase.go
    ├── util.go
    ├── validators.go
    ├── vbr.go
    ├── volume.go        # volume identity and geometry accessors
    └── walk.go          # Walk and WalkOptions
```

The module currently targets Go 1.25 as declared in `go.mod`.

The import path is `github.com/aoiflux/libxfat`, unchanged. The current release
is v1.5.0. Walks no longer step over part of a damaged volume in silence:
`StopOnReadError` refuses every omission of live data, and `OnSkip` reports each
one, including entry sets the parser could not assemble. Extraction no longer
loses, overwrites or misplaces evidence ([issue #2](https://github.com/aoiflux/libxfat/issues/2)):
it stays inside the destination, refuses what is already there, and reports
every entry it did not write whole. `ExtractEntryContent` now refuses a path
that exists, which breaks a caller that overwrote on purpose - see
[RELEASE_NOTES.md](RELEASE_NOTES.md). v1.4.2 before it stopped dropping names of
241 to 255 code units, and v1.4.1 added `WalkOptions.OnSkip` and
`OnRecoveredScan`. v1.4.0 added a file-relative offset to every extent and a
schema-version header to the report, and v1.3.0 renamed and removed some
exported API; see [CHANGELOG.md](CHANGELOG.md) for each release and why.

## Quick Start

```go
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/aoiflux/libxfat"
)

func main() {
	imageFile, err := os.Open("disk.exfat")
	if err != nil {
		log.Fatal(err)
	}
	defer imageFile.Close()

	fs, err := libxfat.New(imageFile, false)
	if err != nil {
		log.Fatal(err)
	}

	rootEntries, err := fs.ReadRootDir()
	if err != nil {
		log.Fatal(err)
	}

	for _, entry := range rootEntries {
		fmt.Printf("name=%q size=%d dir=%t special=%t virtual=%t\n",
			entry.Name(),
			entry.Size(),
			entry.IsDir(),
			entry.IsSpecialFile(),
			entry.IsVirtualEntry(),
		)
	}

	allocated, err := fs.AllocatedClusters()
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("cluster size: %d bytes\n", fs.ClusterSize())
	fmt.Printf("allocated clusters: %d\n", allocated)
	fmt.Printf("used space: %d%%\n", fs.PercentInUse())
}
```

The second argument to `libxfat.New` is `optimistic`:

- `false`: strict mode, preferred for forensic use.
- `true`: skip strict VBR offset verification when working with less reliable
  images or embedded volumes.

You can also pass an optional sector offset if the exFAT filesystem starts
inside a larger image:

```go
fs, err := libxfat.New(imageFile, false, 2048)
```

### Opening Without A File

`NewFromReaderAt` accepts any `io.ReaderAt`, so a volume can be parsed straight
out of a decoded container (EWF, VHD, ...) or an in-memory buffer with no
temporary file in between:

```go
fs, err := libxfat.NewFromReaderAt(device, deviceSize, false, 2048)
```

`size` may be `0` if unknown, but supplying it is worthwhile: it turns a read
past the end of a truncated or malformed image into a clean
`io.ErrUnexpectedEOF` instead of deferring to whatever the reader does with an
out-of-range offset.

Reads no longer move a shared seek cursor, so several independently opened
volumes may share one reader concurrently. A single `ExFAT` value is still not
safe for concurrent use — directory parsing keeps mutable state on it — so open
one per goroutine.

### Opening A Partition

Strict mode cross-checks the `PartitionOffset` recorded in the volume boot
record against where the volume was opened. That works for a whole-disk image,
but not for a reader already scoped to a partition: the reader starts at byte 0
while the volume still records its true LBA, and the two disagree.

`Open` separates the two facts:

```go
partition := io.NewSectionReader(disk, partitionStart, partitionLength)

fs, err := libxfat.Open(libxfat.Source{
    Reader:       partition,
    Size:         partitionLength,
    Strict:       true,
    PartitionLBA: 2048, // where the partition table says this volume lives
})
```

Set `IgnorePartitionOffset` instead when the LBA is unknown. Many imaging tools
and virtual disk formats write a zero `PartitionOffset` regardless of where the
volume actually sits, so this is a legitimate setting rather than an escape
hatch — but it does discard one consistency signal.

### Name Checksum Verification

The other half of strict mode is verifying each directory entry set against the
`EntrySetChecksum` recorded in its primary record. A mismatch means the set was
damaged after it was written — a partial overwrite, a torn write, a record
reused by a later file.

A mismatch never costs you the name. The bytes on disk are what they are, and a
name parsed out of a damaged set is still the only record of what the file was
called, so it is always returned and the verdict travels alongside it:

```go
for _, entry := range entries {
    if err := entry.NameChecksumError(); err != nil {
        log.Printf("unverified: %v", err)   // entry.Name() is still populated
    }
}
```

- `NameChecksumVerified()` — checked and matched.
- `NameChecksumMismatch()` — checked and disagreed.
- `NameChecksumError()` — the mismatch as an `error` wrapping
  `ErrNameChecksumMismatch`, or `nil`.
- `EntrySetChecksums()` — the recorded and computed values, plus whether the
  comparison ran at all.

Both predicates are false in optimistic mode, which keeps *not checked*
distinguishable from *checked and passed*: a report cannot claim integrity it
never tested.

Set `Source.RejectChecksumMismatch` to drop mismatched entry sets outright. It
only applies alongside `Strict`, and it is off by default — for most evidence
work a damaged entry is more interesting than a missing one.

### Name Hash Verification

Alongside the entry set checksum, each file entry set records a hash of its own
up-cased name. The two are independent statements about the same bytes, and they
can disagree — a name rewritten in place with the checksum recomputed but the
hash left stale passes one and fails the other. For evidence work, that
disagreement is the interesting part:

```go
switch err := fs.VerifyNameHash(entry); {
case errors.Is(err, libxfat.ErrNoNameHash):
    // Not a file entry set — $MBR, $BitMap and friends record no hash.
case errors.Is(err, libxfat.ErrNameHashMismatch):
    log.Printf("name does not match its recorded hash: %v", err)
case err != nil:
    log.Printf("could not check: %v", err)   // e.g. ErrUpcaseTableNotFound
}
```

Hashing is defined in terms of the volume's own up-case table, not Unicode's
rules or `strings.ToUpper` — the hash was computed with that table, so anything
else yields mismatches that mean nothing. The table is read from the volume on
demand and exposed directly, since "equal names" in exFAT means whatever the
volume says it means:

- `UpcaseString(s string) (string, error)` — fold through the volume's table.
- `NameHash(name string) (uint16, error)` — the hash the volume would record.
- `Entry.RecordedNameHash() (uint16, bool)` — the stored value.
- `Entry.RawName()` — the name as recorded, without the deleted marker, the
  placeholder for a nameless entry, or any composed path.

### Entries With No Name

An entry set whose name records decode to nothing — absent, or all NUL — leaves
the entry with no name at all. That is worse than it sounds: traversal treats a
nameless directory as unreadable, so everything beneath it drops out of a walk
without an error.

Entries are located by cluster, not by name, so nothing has to be lost. Such an
entry is given a placeholder keyed to its first cluster, `$Unnamed-<cluster>`,
which is stable between runs and distinct between siblings, and it reports
`HasSyntheticName()`:

```go
if entry.HasSyntheticName() {
    // Name() is the library's invention, not a name off the volume.
}
```

Check it anywhere a name reaches a person or a report. The placeholder keeps the
subtree addressable; it is not evidence.

## Core API

### Open And Inspect

- `New(imagefile *os.File, optimistic bool, offset ...uint64) (*ExFAT, error)`
- `NewFromReaderAt(r io.ReaderAt, size int64, optimistic bool, offset ...uint64) (*ExFAT, error)`
- `Open(src Source) (*ExFAT, error)`
- `ReadRootDir() ([]Entry, error)`
- `ReadDir(entry Entry) ([]Entry, error)`
- `ReadDirs(entries []Entry) ([]Entry, error)`
- `AllEntries(rootEntries []Entry, indexable ...bool) ([]Entry, error)`
- `ContiguousFiles(rootEntries []Entry) ([]Entry, error)`
- `ContiguousFilePaths(entries []Entry, path string) ([]Entry, error)`

`ContiguousFiles` and `ContiguousFilePaths` apply the same test to the same tree,
so they select the same entries and differ only in whether paths are composed.
The synthetic `$MBR` and `$FAT1` appear in both, at the root.

Read what that test excludes before choosing either: as its name now says, it
keeps only *contiguous* files, so **every fragmented file on the volume is
absent**. Use `Walk` for anything that needs to see the whole tree.

### Walk The Tree

- `Walk(ctx context.Context, fn func(path string, parentFirstCluster uint32, entry Entry) error) error`
- `WalkWithOptions(ctx context.Context, opts WalkOptions, fn ...) error`

One pre-order, depth-first pass in disk order, with a cycle guard, a depth cap and
a cancellable context. The path is handed to the callback rather than written into
the entry, so `Entry.Name()` stays the bare name at every depth. Nothing is
filtered on fragmentation. `WalkOptions` opts into deleted records
(`IncludeDeleted`), into the surviving children of a deleted directory
(`DescendDeletedDirectories`), and into the free-space sweep
(`IncludeRecovered`), which reports its carvings under `RecoveredPath`.

A walk can lose part of a volume in three ways. It can report a directory but not
descend into it: the directory is unreadable, on the depth limit, already walked,
naming a cluster outside the heap, or deleted with its cluster taken again. It
can read only part of a directory. Or it can find a live entry set it cannot
assemble into an entry. Each otherwise looks like nothing at all: an empty
directory, a complete one, a file that was never there.

`OnSkip` hears about every one, exactly once, with the path, the entry, a
`SkipReason` and the error behind it:

| Reason | Meaning | Children delivered |
|---|---|---|
| `SkipReadError` | the directory could not be read | none |
| `SkipDepthLimit` | the directory sits on `MaxDepth` | none |
| `SkipRevisit` | its first cluster was already walked: a cycle or cross-link | under the first path |
| `SkipInvalidCluster` | its first cluster is outside the heap | none |
| `SkipDeletedUnrecoverable` | deleted, and its first cluster is in use again | none |
| `SkipPartialRead` | read only in part; the error says what cut it short | those read before the cut |
| `SkipEntrySetDropped` | a live entry set would not parse; the path is its directory | all but that set |

The first five match the sibling `libfat`; the last two are exFAT's own. With
`IncludeRecovered`, `OnRecoveredScan` receives the sweep's `RecoveredScanResult`,
whose `Truncated` says part of the heap was never swept.

```go
err := fs.WalkWithOptions(ctx, libxfat.WalkOptions{
	OnSkip: func(path string, e libxfat.Entry, reason libxfat.SkipReason, err error) error {
		log.Printf("not delivered: %s (%s): %v", path, reason, err)
		return nil
	},
}, fn)
```

For all or nothing, set `StopOnReadError`. The walk then either delivers every
live entry it reaches, or stops at the first it cannot deliver and returns a
`*SkipError` naming it. What a valid volume produces or the caller asked for -
`SkipRevisit`, `SkipDepthLimit` under a `MaxDepth` you set,
`SkipDeletedUnrecoverable`, and a deleted directory's partial read or missing
cluster - is reported to `OnSkip` and does not stop it.

```go
err := fs.WalkWithOptions(ctx, libxfat.WalkOptions{StopOnReadError: true}, fn)
var skip *libxfat.SkipError
if errors.As(err, &skip) { // errors.Is(err, libxfat.ErrWalkIncomplete) holds too
	log.Fatalf("refusing an incomplete walk: %s (%s): %v", skip.Path, skip.Reason, skip.Err)
}
```

### Read File Content

- `OpenEntry(entry Entry) (*File, error)`
- `ReadEntry(entry Entry) ([]byte, error)`
- `File`: `Read`, `ReadAt`, `ReadAll`, `WriteTo`, `Seek`, `Reader`, `ReaderAt`,
  `SectionReader`, `Size`, `ValidSize`, `Fragments`, `Slack`, `Unwritten`

Reads are clamped to the bytes actually *located*, never to the size the
directory entry records, so a truncated or broken chain yields what is there and
says so rather than padding.

### Map File Extents

- `FragmentOffsets(entry Entry) ([]Range, error)`
- `FragmentOffsetsWithOptions(entry Entry, opts FragmentOptions) (*FragmentResult, error)`
- `IsFragmented(entry Entry) (bool, error)`
- `SlackRange(entry Entry) (Range, bool, error)`
- `UnwrittenRanges(entry Entry) ([]Range, error)`
- `IsClusterAllocated(cluster uint32) (bool, error)`
- Free functions: `TotalLength([]Range)`, `IsFragmented([]Range)`, `Coalesce([]Range)`

`Range` gives absolute byte offsets and lengths, coalesced into runs, so a
changed-range list can be intersected against a file's extents without reading
any file data. Each run also carries `FileOffset`, where it begins in the file's
own byte space, so a changed image range maps back to a position inside the file
without the caller accumulating lengths. The slice is in file order, sorted by
`FileOffset` and gap-free; `Length` counts only the file's own bytes, with
cluster slack left to `SlackRange` and the never-written tail to
`UnwrittenRanges`. `Range`'s documentation states all of this in full. `FragmentResult` carries the provenance: `ChainWalked`,
`NoFatChain`, `Assumed`, `Truncated`, `ChainBroken`, `LoopDetected`,
`FirstClusterReallocated`, `AllocationContradiction`, `ValidBytes`.

### Identify Entries

- `FileID(entry Entry) (FileID, bool)`
- `Entry.EntrySetOffset() (int64, bool)`
- `Entry.ParentFirstCluster()` and `Entry.EntrySlotIndex()`

`FileID` is a parent cluster plus a logical slot index: stable across the parent
directory being relocated, and explicitly best-effort. Read its documentation
before using it for rename detection — a reused slot carries its predecessor's
identity exactly, and no field on an exFAT volume distinguishes the two.

### Report A Volume

- `Report(name string) (*ExFATReport, error)`
- `ReportDeep(name string) (*ExFATReport, error)`
- `ReportWithOptions(name string, opts ReportOptions) (*ExFATReport, error)`
- `ReportWithOptionsContext(ctx context.Context, name string, opts ReportOptions) (*ExFATReport, error)`
- `WriteReport`, `WriteReportDeep`, `WriteReportWithOptions`,
  `WriteReportWithOptionsContext` — the same four, encoded as indented JSON
- `(*ExFATReport).Summary()`, `FilterFiles`, `FilesByType`, `DeletedFiles`,
  `RecoveredFiles`, `FragmentedFiles`, `AssumedFiles`

A report is one document: a provenance header, an `ExFATMeta` block describing the
volume, and one `ExFATFile` row per entry carrying its identity, its extents and how
those extents were derived. The header is `schema_version` (the document shape, the
constant `ReportSchemaVersion`), `library_version` and `generated` - a report is
evidence, and a consumer reading one years later has to be able to pin the schema it
understands and reject one it does not. `generated` is wall-clock time and the only
field that differs between two reports of an unchanged volume, so exclude it when
hashing a report to detect change. It is the form for a consumer that does not link against this
library, and it follows the same two rules the API does — an identity scalar is
never omitted when zero, and a provenance flag is never omitted when false,
because a missing key and a recorded `false` mean entirely different things to
whoever reads the document later.

`ReportDeep` searches more places; it never weakens the evidence. In particular it
does not set `Fragments.AssumeContiguous`, so no row in it carries a hypothesised
extent unless the caller asked for one through `ReportWithOptions`.

### Capabilities

- `Capabilities() Capabilities`

What the format records, as opposed to what this volume happens to hold. The
answers that matter are the negative ones: exFAT has no metadata-change time, no
POSIX ownership, no extended attributes, and — the consequential one — no reusable
file identity, so `StableFileIdentity` and `IdentityReuseCounter` are both false
and a `FileID` is an address rather than an identity. `SecondFAT` is the one field
read from the volume in hand rather than fixed by the format.

The same block is embedded in every report, so a document read back later still
says what its filesystem could and could not record.

### Extract Data

- `ExtractEntryContent(entry Entry, dstpath string) error`
- `ExtractAllFiles(ctx context.Context, dstdir string) error`
- `ExtractAllFilesWithOptions(ctx context.Context, dstdir string, opts ExtractOptions) error`

`ExtractAllFiles` walks the live tree and writes each directory and file beneath
`dstdir` under the name the volume records. It creates `dstdir` if needed, and
writes nothing to stdout. Extraction is built so that a crafted image, or whatever
is already in the destination, cannot make it lose or misplace evidence:

- **Nothing outside `dstdir` is written.** Every path is resolved through an
  `os.Root`, so neither a name on the volume nor a link in the destination can
  lead out of it.
- **Nothing is overwritten or followed.** A file, directory, symbolic link,
  junction or hard link already at a target path is left alone, and that entry is
  refused with an error matching `fs.ErrExist`. Extracting twice into one
  directory writes nothing the second time and says so for each entry.
- **A name the host would mishandle is refused, not renamed**, because the name is
  evidence. Each refusal wraps `ErrNameRefused` and names the rule, and everything
  beneath a refused directory is refused with `ErrParentNotExtracted`.
- **Every entry is accounted for.** A nil error means every entry was written
  whole under its own name. Otherwise the error is an `errors.Join` of one
  `*ExtractError` per entry that was not, and one failure never stops the rest.

Which names are refused:

| Name | Windows | Linux, macOS | With `PortableNames` |
|---|---|---|---|
| A control character, or any of `" * / : < > ? \` and the vertical bar | refused | refused | refused |
| `.` or `..` | refused | refused | refused |
| Ends in a dot or a space (`dot.`, `space `) | refused | extracted | refused |
| A device name, with or without an extension (`NUL`, `COM1`, `nul .txt`) | refused | extracted | refused |
| One name twice, or two differing only in case on a case-insensitive host | second refused | second refused | second refused |

The first two rows are names exFAT itself forbids, so only a crafted or damaged
volume holds them; they are refused everywhere so an image extracts to the same
files on every host. Set `PortableNames` when extracting onto a Windows
filesystem from another host, such as an NTFS mount or `/mnt/c` under WSL. Use
`ExtractEntryContent` to write a refused entry to a path you choose.

`ExtractAllFilesWithOptions` adds an `OnEntry` callback that receives one
`ExtractRecord` for every entry the walk reaches. Each record gives the evidence
path, where the entry was written (`HostPath`), an outcome (`extracted`,
`incomplete`, `refused` or `not-applicable`), the bytes written and the error.
Supplementary records cover a directory whose contents the walk could not deliver
(`contents-not-walked`, carrying the walk's `SkipReason`), and an entry the host
does not list under the name it was created with (`name-altered`). After
extraction, each directory is listed once to check the names in it; set
`SkipNameVerification` to skip that. With `OnEntry` set, failures go only to the
callback, and the error returned just counts them:

```go
err := fs.ExtractAllFilesWithOptions(ctx, outdir, libxfat.ExtractOptions{
    OnEntry: func(r libxfat.ExtractRecord) error {
        if r.Outcome != libxfat.OutcomeExtracted && r.Outcome != libxfat.OutcomeNotApplicable {
            log.Printf("%s %s: %v", r.Outcome, r.Path, r.Err)
        }
        return nil
    },
})
if errors.Is(err, libxfat.ErrExtractionIncomplete) {
    // Something was not extracted whole; OnEntry has said what.
}
```

`ExtractEntryContent` writes one entry to a new file at `dstpath`. Like
extraction of the whole tree, it refuses a path that already exists, including a
link, with an error matching `fs.ErrExist`. It does not check the name, because the
caller chose the path.

### Deleted Entry Recovery

- `RecoverDeletedEntries() ([]Entry, error)`
- `RecoverDeletedEntriesContext(ctx context.Context) ([]Entry, error)`

### Volume Statistics

- `VolumeLabel() (string, error)`
- `UpcaseString(s string) (string, error)`
- `NameHash(name string) (uint16, error)`
- `VerifyNameHash(entry Entry) error`
- `ClusterSize() uint64`
- `AllocatedClusters() (uint32, error)`
- `FreeClusters() (uint32, error)`
- `PercentInUse() byte`
- `CountClusters(entry Entry) (int, error)`
- `ClusterList(entry Entry) ([]uint32, uint64, error)`
- `ClusterOffset(cluster uint32) (uint64, error)`

`ClusterList` describes entries that live in the cluster heap. The synthetic
`$MBR`, `$FAT1` and `$FAT2` entries do not, so it returns `ErrNoClusterMapping`
for them; locate those with `entry.RegionOffset()` plus `entry.Size()`, or with
`FragmentOffsets`, which accepts them and returns the one range they occupy.

### Volume Identity And Geometry

- `VolumeSerialNumber() uint32`, `FilesystemRevision() (major, minor byte)`
- `VolumeFlags() uint16`, `ActiveFAT() int`, `VolumeDirty() bool`, `MediaFailure() bool`
- `ActiveFatOffset() int64` — the FAT chain walks actually read
- `Base() int64`, `PartitionOffset() uint64`, `VolumeSize() uint64`
- `BytesPerSector() uint32`, `SectorsPerCluster() uint32`, `ClusterCount() uint32`
- `RootDirCluster() uint32`, `ClusterHeapOffset() int64`
- `FatOffset() int64`, `FatSize() uint64`, `FatCount() byte`

`VolumeDirty` is the one to read first on an acquired image: it says the volume
was not cleanly unmounted, and so that its bitmap, directory records and FAT need
not agree with each other.

`ActiveFAT` and `ActiveFatOffset` differ from `FatOffset` only on a TexFAT volume,
which is the only kind with two FATs. Chain walks read the table the volume's
`ActiveFAT` flag names; where a volume records one FAT and an active index of 1 -
which is malformed - the recorded index is still reported while the walk keeps
reading the only FAT that exists.

### Entry Helpers

Each parsed directory item is represented by `Entry`. `Name()` is the name as
recorded on the volume, with nothing appended - not even for a deleted entry, whose
record is reported through `IsDeleted()` instead. Common helpers include:

- `Name()`
- `Size()`
- `ValidDataSize()`
- `FirstCluster()`
- `EntryType()`
- `Attributes()`
- `IsDir()` and `IsFile()`
- `IsDeleted()`
- `IsInUse()`
- `IsSpecialFile()`
- `IsVirtualEntry()`
- `IsRegion()` and `IsMetadataStream()`
- `RegionOffset() (uint64, bool)`
- `IsContiguous()` — the volume recorded `NoFatChain` for this stream
- `AllocationPossible()` — the record says its first cluster and size mean something
- `SecondaryFlags() byte` — the raw `GeneralSecondaryFlags`, including bits this
  library does not interpret
- `IsContiguousFile()` — the filter `ContiguousFiles` applies
- `NameChecksumVerified()` and `NameChecksumMismatch()`
- `NameChecksumError() error`
- `EntrySetChecksums() (expected, computed uint16, checked bool)`
- `HasSyntheticName()`
- `RawName()`
- `RecordedNameHash() (uint16, bool)`

### Timestamps

- `ModifiedTime() time.Time`
- `CreatedTime() time.Time`
- `AccessedTime() time.Time`
- `Timestamps() Timestamps`

All three getters return UTC, or the zero `time.Time` when the volume records
no usable value — check `IsZero()` rather than assuming a real date.

Two properties of exFAT are worth knowing before relying on these:

**There are three timestamps, not four.** exFAT stores creation, last
modification and last access. There is no Unix-`ctime` equivalent, so in MACB
terms an entry supplies M, A and C, with B (birth) being the same value as
creation. Creation and modification carry an extra 10ms-resolution field;
access does not, so access times always land on a two-second boundary.

**Stored times are wall-clock readings, not instants.** Each timestamp has a
companion UTC offset byte, and only that byte makes the reading absolute. When
a volume records no offset the getters return the stored wall clock as though it
were UTC, which may be wrong by the writing system's time zone. `Timestamps`
reports which case applies, and also returns the readings exactly as stored:

```go
ts := entry.Timestamps()
if ts.ModifiedOffsetValid {
    fmt.Println("anchored:", ts.Modified)          // true UTC
} else {
    fmt.Println("unanchored:", ts.ModifiedLocal)   // wall clock, zone unknown
}
```

## Special And Virtual Entries

`ReadRootDir()` returns both normal filesystem entries and metadata entries.

Special entries are real exFAT metadata records found in the image, including:

- `$BitMap`
- `$UpCase`
- `$Volume GUID`
- `$TexFAT`
- `$ACT`

Virtual entries are synthetic helpers added by the library to make filesystem
metadata easier to inspect from the root listing, including:

- `$MBR`
- `$FAT1`
- `$FAT2`

Use `entry.IsSpecialFile()` and `entry.IsVirtualEntry()` to distinguish them
from regular files and directories. Both go by record type, never by name.
exFAT reserves none of these names, so a volume can hold a real file or
directory called `$BitMap` or `$MBR`, and it is walked, listed and read like any
other entry. A real `$OrphanFiles` directory in the root shares its path with the
synthetic one; `EntryType()` tells them apart, 0xFF being the library's own.

`$FAT2` is emitted only when the volume boot record declares two FATs, as TexFAT
volumes do; comparing the two tables is itself an evidentiary signal.

These entries are readable as well as listable. `ExtractEntryContent` accepts
the cluster-backed metadata streams (`$BitMap`, `$UpCase`) and the region-backed
synthetic entries (`$MBR`, `$FAT1`, `$FAT2`) alongside regular files:

```go
for _, entry := range entries {
    if entry.IsMetadataStream() || entry.IsRegion() {
        err := fs.ExtractEntryContent(entry, filepath.Join(outdir, entry.Name()))
        // ...
    }
}
```

Joining an entry's name onto a directory is safe here only because these names
are the library's own. Do not use that pattern for ordinary entries: a name on a
crafted volume can be `..`, contain a separator, or be a Windows device name.
`ExtractAllFilesWithOptions` checks names; `ExtractEntryContent` writes wherever
it is told.

## Examples

Runnable examples live under `examples/`.

```bash
go run ./examples/list-root -image /path/to/volume.exfat
go run ./examples/list-all -image /path/to/volume.exfat
go run ./examples/volume-stats -image /path/to/volume.exfat
go run ./examples/extract-all -image /path/to/volume.exfat -out ./recovered
go run ./examples/report -image /path/to/volume.exfat -summary
```

Common flags:

- `-image`: path to the exFAT image file.
- `-optimistic`: skip strict VBR offset verification.
- `-offset`: sector offset where the exFAT volume begins.

The example programs cover:

- Listing root directory entries, including metadata and virtual entries.
- Walking the whole tree and printing each entry's kind, marks, identity and path.
- Reporting volume and allocation statistics.
- Extracting the whole tree into an output directory, and listing every entry not
  extracted whole.
- Writing the JSON report, or its aggregate counters with `-summary`.

## Testing

Run the full test suite with:

```bash
go test ./...
```

The repository includes both package-level tests and higher-level tests under
`tests/` that exercise:

- VBR validation.
- FAT loop and EOF-range handling.
- Root directory parsing.
- Virtual and special entry behavior.
- Allocation bitmap counting.
- Extraction safety: names a host would mishandle, links, junctions, hard links
  and existing files in the destination, repeat runs, damaged files, and the one
  record each entry gets.
- Equivalence between the `*os.File` and `io.ReaderAt` paths.
- Partition-relative and 4096-byte-sector volumes.
- Timestamp decoding, including UTC offsets and malformed dates.
- Walk completeness: every way a walk can lose part of a damaged volume is
  reported to `OnSkip` once, and refused under `StopOnReadError`.

Concurrency is worth checking too, since several volumes may share one reader:

```bash
go test -race ./...
```

### Fuzzing

Three targets cover the parsers that walk attacker-controlled lengths and counts:

```bash
go test -fuzz FuzzParseVBRData -fuzztime 60s .
go test -fuzz FuzzParseDirChunk -fuzztime 60s .
go test -fuzz FuzzOpen -fuzztime 60s .
```

One more holds the walk to its contract. It damages a volume in ways the library
can detect and checks that a walk returning nil either delivered everything or,
without `StopOnReadError`, called `OnSkip`:

```bash
go test -fuzz FuzzWalkNeverLosesSilently -fuzztime 60s -fuzzminimizetime 5s ./tests/
```

Another holds extraction's name check to its promise, that a name it accepts is
one local path component:

```bash
go test -fuzz FuzzExtractName -fuzztime 60s .
```

### Real Images

The synthetic image the unit tests build is deliberately tiny: a single-cluster
root directory, no subdirectories, no fragmented files. That leaves FAT chain
walking, multi-cluster directories and fragmented extraction untested against
anything a real formatter produced.

Point `LIBXFAT_CORPUS` at a directory of exFAT images to close that gap without
committing binary fixtures:

```bash
LIBXFAT_CORPUS=/path/to/images go test ./tests/ -run Corpus -v
```

Images may be raw volume dumps or whole-disk images with a partition table; the
harness locates the volume boot record either way. It checks that fragments land
inside the image, that extracted content is exactly the advertised length, that
valid data length never exceeds allocated length, and that timestamps are either
absent or plausible. Volumes formatted by Windows, by macOS and by `mkfs.exfat`
are all worth including, since the three disagree about the number of FATs, the
sector size, and whether a UTC offset is recorded at all.

## Notes On Robustness

Parser hardening in this repository includes:

- Better bounds checking when reading cluster-backed records.
- Safer UTF-16 filename decoding.
- Directory-set checksum validation.
- Validation helpers for key exFAT directory record types.
- More reliable handling of short bitmaps, FAT loops, and truncated images.
- Reporting a record that contradicts itself - one naming a first cluster while
  its own flags say no allocation is possible - rather than reading it as though
  it agreed with itself.
- Reading the FAT the volume's `ActiveFAT` flag names, and ignoring that flag when
  it selects a second FAT the volume does not have.

## Repository Layout

```text
.
|-- xfat.go           # entry point: package docs, Source, and the constructors
|-- walk.go           # Walk, WalkWithOptions, WalkOptions
|-- context.go        # how cancellation is paced across an operation
|-- dir.go            # directory parse entry points, extraction, deleted carving
|-- parser.go         # dirParser: the state of one directory parse
|-- fragment.go       # Range, FragmentResult, and the extent API
|-- chain.go          # the FAT walk that reads only FAT entries
|-- file.go           # OpenEntry and *File
|-- extent_reader.go  # io.ReaderAt and io.Reader over a file's ranges
|-- identity.go       # FileID, and an entry's own address
|-- report.go         # the JSON report: ExFATReport and its rows
|-- capabilities.go   # what the format can record, as opposed to what it holds
|-- volume.go         # the volume's identity and geometry
|-- vbr.go            # VBR parsing
|-- cluster.go        # cluster traversal and content reads
|-- reader.go         # bounds-checked reads against the backing io.ReaderAt
|-- dir_record.go     # 32-byte directory record view
|-- entry.go          # the contiguous-file filter
|-- upcase.go         # up-case table and name hashing
|-- timestamp.go      # exFAT timestamp decoding
|-- struct.go         # core ExFAT, VBR, and Entry types
|-- util.go           # shared parsing helpers
|-- validators.go     # exFAT directory-record validation helpers
|-- examples/         # runnable example programs
`-- tests/            # higher-level behavioral tests
```

## Contributing

- **🐛 [Report Issues](https://github.com/aoiflux/libxfat/issues)**: Submit bugs
  found or log feature requests for the `libxfat` project.
- **💡
  [Submit Pull Requests](https://github.com/aoiflux/libxfat/blob/main/CONTRIBUTING.md)**:
  Review open PRs, and submit your own PRs.

Issues and pull requests are welcome. If you change parsing behavior, prefer
adding or updating tests in the same change so malformed-image handling and
metadata behavior remain covered.

## Citation

Gogia, G., & Rughani, P. (2024). Parex: A novel exfat parser for file system
forensics. Computación y Sistemas, 28(2). https://doi.org/10.13053/cys-28-2-4804

## Paper

## [PAREX: A Novel exFAT Parser for File System Forensics](https://www.scielo.org.mx/scielo.php?script=sci_arttext&pid=S1405-55462024000200421#:~:text=This%20research%20proposes%20a%20novel%20open-source%20exFAT%20file,of%20disk%20images%20ranging%20from%201MiB%20to%201TiB)
