# Examples

This folder contains small runnable programs that show the public libxfat API in
common inspection and extraction workflows.

## Run An Example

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

The `extract-all` example also requires:

- `-out`: output directory where recovered files will be written. It is created
  if missing, and nothing already in it is overwritten.

and accepts:

- `-portable`: refuse names Windows cannot store, such as `NUL` or `file.`, on
  any host.

The `list-all` example also accepts:

- `-deleted`: report deleted and recovered entries alongside the live tree.

The `report` example also accepts:

- `-deep`: also report deleted records, entries carved from free space, cluster
  slack and never-written tails.
- `-summary`: print the aggregate counters instead of the JSON document.
- `-out`: write the document to a file instead of stdout.

## Included Programs

- `list-root`: open an image and print root directory entries, including
  metadata and virtual entries.
- `list-all`: walk the volume with `WalkWithOptions` and print one line per
  entry - kind, marks, size, `FileID` and full path. Pass `-deleted` to include
  deleted records, descend deleted directories, and report entry sets carved out
  of free space.
- `volume-stats`: parse the root directory and report volume label, cluster
  size, used space, allocation counts, and metadata entry totals.
- `extract-all`: extract the whole live tree into an output directory, print each
  entry not extracted whole with the reason, and exit with status 1 if any was
  not. `-portable` refuses names Windows cannot store on any host.
- `report`: write the volume's JSON report - geometry, what the format can
  record, and one row per entry with its identity, its extents and how those
  extents were derived. `-summary` prints the counters instead, including the
  recorded fullness hint beside the count from the allocation bitmap, which on a
  real volume routinely disagree.
