package libxfat

import (
	"errors"
	"fmt"
)

// dirParser is the state of one directory parse.
//
// It exists so that *ExFAT carries no mutable parse state, which is what lets two
// goroutines read two directories of one volume. The sibling FAT library reaches
// the same property the same way, by keeping a traversal's state in its own value
// rather than on the volume handle.
//
// A dirParser is created per parse and discarded afterwards. Nothing it holds is
// handed out: the names a caller receives are strings copied out of nameBytes, so
// the buffers below can be reused freely without a caller ever observing it.
type dirParser struct {
	// v is geometry and the backing reader. It is never written through here.
	v *VBR

	// The validation policy is copied at construction, so a parse in flight
	// cannot observe a change to the volume's settings partway through.
	optimistic             bool
	rejectChecksumMismatch bool

	// Per-record cursor within the chunk being parsed.
	offset  int
	dirtype byte

	// Entry-set assembly. An entry set spans several 32-byte records, and may
	// span a cluster boundary, so this state outlives a single record and a
	// single chunk.
	entry            Entry
	virtualEntry     Entry
	entryState       int
	remainingSC      int
	setChecksum      uint16
	expectedChecksum uint16
	expectedSC       int
	expectedNameLen  int
	nameUnits        []uint16
	nameBytes        []byte
	setInUse         bool
	sawStream        bool
	sawName          bool
	// streamProblem says why the set's stream extension was refused, and
	// setProblem why the set as a whole cannot become an entry. Both are noted as
	// the offending record is read and acted on only when the set's last
	// secondary arrives, so a set is always consumed whole and the records after
	// it are never mistaken for its continuation.
	streamProblem error
	setProblem    error

	// recordDrops makes the parser keep an account of the live entry sets it
	// could not assemble, in dropped, for a caller that reports them. It is off
	// for the free-space carver, which reads records nothing reaches any more and
	// would otherwise accumulate an account of every damaged one on the volume.
	recordDrops bool
	dropped     []droppedSet

	// Where the bytes being parsed live, so that an entry can carry its own
	// address rather than leaving the caller to reconstruct one.
	//
	// parentCluster describes the directory and outlives the whole parse;
	// chunkCluster and slotBase describe the chunk currently in hand and advance
	// with it. A fragmented directory needs no special handling here: the cluster
	// is whichever one the chain walk actually reached, so an offset derived from
	// it is where the bytes are rather than where a contiguous directory would
	// have put them.
	parentCluster uint32
	chunkCluster  uint32
	slotBase      uint32

	// out collects what the parse learned about the volume rather than about any
	// one entry.
	out parseOutputs
}

// droppedSet is a live file entry set the parser found but could not assemble
// into an entry. entry is what was assembled before the set died - always its
// address, and its stream and name when those records were read - and err wraps
// ErrEntrySetDropped with the reason.
type droppedSet struct {
	entry Entry
	err   error
}

// Bits of an entry's type byte, section 6.2.1 of the specification, beyond the
// in-use bit entryInUse tests.
const (
	// entryTypeSecondary is TypeCategory: set for a secondary entry, which
	// belongs to the set its primary opened, and clear for a primary.
	entryTypeSecondary = 0x40
	// entryTypeBenign is TypeImportance: set for an entry an implementation that
	// does not recognise it may skip, and clear for one it must not.
	entryTypeBenign = 0x20
)

// unlocatedChunk is what a caller passes for a chunk it cannot place on the
// image - a hand-built test fixture, or a buffer assembled from somewhere other
// than the cluster heap. Cluster 0 is not addressable on exFAT, where the heap
// starts at 2, so it cannot be mistaken for a real location: entries parsed from
// such a chunk report no entry-set offset, rather than a plausible wrong one.
const unlocatedChunk uint32 = 0

// parseOutputs are the facts a directory parse discovers about the volume itself:
// its label, and where its $BitMap and $UpCase streams live.
//
// They are collected here and published by the caller rather than written into
// shared state from inside the record loop. That is not only a concurrency
// concern. These are root-directory records by specification, and publishing them
// from wherever they happened to be parsed meant a $BitMap record in a
// subdirectory silently repointed the allocation bitmap for the whole volume -
// and with it every answer RecoverDeletedEntries gives.
type parseOutputs struct {
	volumeLabel string
	sawLabel    bool
	bitmapEntry Entry
	sawBitmap   bool
	upcaseEntry Entry
	sawUpcase   bool
}

// newDirParser starts a parse over the volume described by v.
func newDirParser(v *VBR, optimistic, rejectChecksumMismatch bool) *dirParser {
	p := &dirParser{
		v:                      v,
		optimistic:             optimistic,
		rejectChecksumMismatch: rejectChecksumMismatch,
	}
	p.resetDirParser()
	return p
}

// resetDirParser returns the parser to its starting state, ready for a fresh
// directory.
func (p *dirParser) resetDirParser() {
	p.entry = Entry{}
	p.virtualEntry = Entry{}
	p.offset = 0
	p.remainingSC = 0
	p.entryState = ENTRY_STATE_START
	p.chunkCluster = unlocatedChunk
	p.slotBase = 0
	p.resetSetAssembly()
}

// inDirectory names the directory whose contents the parser is about to read, so
// that the entries it yields can name their parent.
//
// It is deliberately not part of resetDirParser: which directory is being read is
// a property of the whole parse, while the chunk position resets with every
// chunk, and RecoverDeletedEntries resets between clusters that have no parent
// directory at all.
func (p *dirParser) inDirectory(firstCluster uint32) {
	p.parentCluster = firstCluster
}

// recordOffset is the absolute image offset of the record under the parser's
// cursor, or zero when the chunk in hand was not placed on the image.
func (p *dirParser) recordOffset() int64 {
	if !p.v.isValidCluster(p.chunkCluster) {
		return 0
	}
	base, err := safeInt64(p.v.getClusterOffset(p.chunkCluster))
	if err != nil {
		return 0
	}
	return base + int64(p.offset)
}

// addressRecord stamps the address of the record under the cursor onto entry.
//
// The slot index is logical - a count of 32-byte slots from the start of the
// directory - and so survives the parent directory being relocated, which the
// absolute offset does not. Both are recorded because they answer different
// questions: one identifies the entry, the other says where to go and read it.
func (p *dirParser) addressRecord(entry *Entry) {
	entry.parentFirstCluster = p.parentCluster
	entry.entrySlotIndex = p.slotBase + uint32(p.offset/EXFAT_DIRRECORD_SIZE)
	entry.entrySetOffset = p.recordOffset()
}

func (p *dirParser) resetSetAssembly() {
	p.setChecksum = 0
	p.expectedChecksum = 0
	p.expectedSC = 0
	p.expectedNameLen = 0
	// Truncated rather than dropped: the parser owns this buffer, never hands
	// it out, and reassembles a name into it for every entry set on the volume.
	p.nameUnits = p.nameUnits[:0]
	p.setInUse = false
	p.sawStream = false
	p.sawName = false
	p.streamProblem = nil
	p.setProblem = nil
}

// beginEntrySet starts assembling a new file entry set from its primary record.
// The pending entry is cleared first: an earlier set that was abandoned partway
// through - a truncated directory, a damaged secondary - would otherwise leave
// its cluster and length behind for this one to inherit.
func (p *dirParser) beginEntrySet(rec dirRecordView) {
	p.entry = Entry{}
	p.resetSetAssembly()

	p.setChecksum = exfatDirSetChecksumAdd(0, rec.data, true)
	p.setInUse = entryInUse(rec.typeByte())
	p.populateDirRecordDel(rec)
	p.expectedSC = int(p.entry.secondaryCount)
	p.expectedChecksum = uint16(rec.byteAt(2)) | (uint16(rec.byteAt(3)) << 8)
}

// setOpen reports whether a file entry set has been begun and has neither
// finished nor been abandoned.
func (p *dirParser) setOpen() bool {
	return p.entryState == ENTRY_STATE_85_SEEN
}

// takeSetRecord applies the record under the cursor, whose type is p.dirtype, to
// file entry set assembly, and reports whether it was a set's record. A record it
// does not take is the caller's to interpret.
//
// While a set is open, every secondary record with the set's allocation state is
// the set's, whatever its type: SecondaryCount counts them all, and the checksum
// covers them all. Counting only the stream and name records meant a set carrying
// a vendor extension never finished, and a valid file vanished.
//
// A secondary whose allocation state disagrees with the set's is not taken into
// it. Type validation masks off the in-use bit, so accepting one would splice a
// deleted name onto a live file; instead a live set it interrupts is abandoned,
// since it can no longer complete. A deleted set is left open, as it always was:
// deleted residue is routinely interleaved with what replaced it.
//
// Any primary record cuts an open set off, because a set's records are
// contiguous. That includes a file entry the validator refuses, which used to
// leave the earlier set open to collect the refused set's secondaries.
func (p *dirParser) takeSetRecord(rec dirRecordView, entries *[]Entry) bool {
	t := p.dirtype
	if p.setOpen() {
		if t&entryTypeSecondary != 0 {
			if entryInUse(t) == p.setInUse {
				p.consumeSecondary(rec, entries)
			} else if p.setInUse {
				p.abandonSet(fmt.Errorf("secondary entry %#02x does not match the set's allocation state", t))
			}
			return true
		}
		p.cutOff(fmt.Sprintf("a %#02x record", t))
	}

	switch t & 0x7f {
	case EXFAT_DIRRECORD_DEL_FILEDIR:
		p.beginEntrySet(rec)
		// Begun before it is judged, so that a refused live set is reported with
		// its address and its primary's fields rather than lost.
		if problem := p.v.fileDentryProblem(rec.data); problem != nil {
			p.abandonSet(problem)
		}
		return true
	case EXFAT_DIRRECORD_DEL_STREAM_EXT, EXFAT_DIRRECORD_DEL_FILENAME_EXT:
		// A stray: slack, residue of a longer set, or the secondaries of a
		// primary that was refused. Folding one into nothing is all there is to
		// do; above all it must not be prepended to the next set.
		return true
	}
	return false
}

// consumeSecondary folds one of the open set's secondaries into it, and completes
// the set when it is the last one SecondaryCount promised.
func (p *dirParser) consumeSecondary(rec dirRecordView, entries *[]Entry) {
	p.setChecksum = exfatDirSetChecksumAdd(p.setChecksum, rec.data, false)

	switch p.dirtype & 0x7f {
	case EXFAT_DIRRECORD_DEL_STREAM_EXT:
		switch {
		case p.sawStream || p.streamProblem != nil:
			p.noteSetProblem(errors.New("second stream extension"))
		default:
			if problem := p.v.fileStreamDentryProblem(rec.data); problem != nil {
				p.streamProblem = problem
				break
			}
			p.populateDirRecordStreamSeen(rec)
			p.expectedNameLen = int(p.entry.nameLen)
			p.sawStream = true
		}
	case EXFAT_DIRRECORD_DEL_FILENAME_EXT:
		p.nameUnits = appendUTF16LEUnits(p.nameUnits, rec.bytes(2, EXFAT_DIRRECORD_SIZE), 15)
		p.sawName = true
	default:
		// A benign secondary - a vendor extension or allocation - may be passed
		// over by a reader that does not know it. A critical one may not: the
		// set means something this parser cannot tell, and guessing would be
		// worse than refusing.
		if p.dirtype&entryTypeBenign == 0 {
			p.noteSetProblem(fmt.Errorf("unrecognised critical secondary entry %#02x", p.dirtype))
		}
	}

	p.remainingSC--
	if p.remainingSC == 0 {
		p.completeSet(entries)
	}
}

// noteSetProblem records why the open set cannot become an entry. The first
// reason is kept; it is the one nearest the damage.
func (p *dirParser) noteSetProblem(err error) {
	if p.setProblem == nil {
		p.setProblem = err
	}
}

// completeSet ends the open set once its last secondary has been read.
func (p *dirParser) completeSet(entries *[]Entry) {
	switch {
	case p.setProblem != nil:
		p.abandonSet(p.setProblem)
	case !p.sawStream:
		// A set with no stream extension has no cluster, no length and no name
		// length; emitting it would invent a file that is not there.
		cause := p.streamProblem
		if cause == nil {
			cause = errors.New("no stream extension")
		}
		p.abandonSet(cause)
	case !p.sawName:
		p.abandonSet(errors.New("no file name entry"))
	default:
		p.finishEntrySet(entries)
	}
}

// cutOff abandons an open set because something other than its own secondaries
// arrived before the last of them: by names what.
func (p *dirParser) cutOff(by string) {
	if !p.setOpen() {
		return
	}
	p.abandonSet(fmt.Errorf("set cut off after %d of %d secondary entries by %s",
		p.expectedSC-p.remainingSC, p.expectedSC, by))
}

// endOfData tells the parser the directory's records are exhausted without an
// end-of-directory record, which is legal for a directory that fills its
// allocation and is the end of whatever set is still open.
func (p *dirParser) endOfData() {
	p.cutOff("the end of the directory's data")
}

// abandonSet closes the open set without yielding an entry, recording it first if
// it was live. Every way a set can fail to become an entry ends here or in
// finishEntrySet's checksum refusal, which is what makes the account complete.
func (p *dirParser) abandonSet(cause error) {
	if p.setOpen() {
		p.entry.name = p.assembleName()
		p.entry.rawName = p.entry.name
		p.recordDrop(p.entry, cause)
	}
	p.clearParsedEntry()
}

// recordDrop adds entry to the account of dropped live sets, if one is kept. A
// deleted set that does not reassemble is not recorded: a healthy volume is full
// of them, half overwritten by whatever replaced them, and none was a live entry.
func (p *dirParser) recordDrop(entry Entry, cause error) {
	if !p.recordDrops || !p.setInUse {
		return
	}
	p.dropped = append(p.dropped, droppedSet{
		entry: entry,
		err:   fmt.Errorf("%w: slot %d: %w", ErrEntrySetDropped, entry.entrySlotIndex, cause),
	})
}

// assembleName decodes the name records read so far.
//
// Name records are fixed at 15 code units each, so the last one is padded past
// the end of the name. A formatter zeroes that padding, but a record reused by a
// later, shorter name need not: NameLength is what says where the name actually
// stops, and without this the residue is read as part of it.
func (p *dirParser) assembleName() string {
	if p.expectedNameLen > 0 && len(p.nameUnits) > p.expectedNameLen {
		p.nameUnits = p.nameUnits[:p.expectedNameLen]
	}
	// Decoded through a buffer the parser owns, so the name costs the one
	// allocation the caller keeps and nothing else.
	p.nameBytes = appendUTF16AsUTF8(p.nameBytes[:0], dropNULs(p.nameUnits))
	return string(p.nameBytes)
}

// finishEntrySet completes the pending entry set and appends it to entries.
//
// The assembled name is always stored. A checksum mismatch says the set is
// damaged, which is a fact worth reporting about the entry - it is not a reason
// to replace the only copy of the name with an empty string, which is what this
// used to do in strict mode, silently rendering every entry on the volume
// nameless and every directory unreadable.
func (p *dirParser) finishEntrySet(entries *[]Entry) {
	checked := !p.optimistic
	verified := p.expectedChecksum == p.setChecksum

	name := p.assembleName()
	p.entry.rawName = name

	// A set whose name records are empty or all NUL leaves nothing to call the
	// entry by, and a directory with no name is treated as unreadable, so the
	// whole subtree below it would disappear without a word. An entry is located
	// by its cluster, not by its name, so there is no reason to lose it: stand a
	// placeholder in, keyed to the cluster so it is stable across runs, and
	// record that the name did not come off the disk.
	if name == "" {
		name = unnamedEntryName(p.entry.entryCluster)
		p.entry.nameSynthetic = true
	}

	p.entry.name = name
	p.entry.nameChecksumChecked = checked
	p.entry.nameChecksumVerified = verified
	p.entry.expectedSetChecksum = p.expectedChecksum
	p.entry.computedSetChecksum = p.setChecksum

	// The caller asked for a set that does not verify to be withheld. Withheld is
	// not the same as never there, so it is recorded as dropped, with the
	// mismatch as the reason.
	if checked && !verified && p.rejectChecksumMismatch {
		p.recordDrop(p.entry, p.entry.NameChecksumError())
	} else {
		*entries = append(*entries, p.entry)
	}

	p.entry = Entry{}
	p.entryState = ENTRY_STATE_LAST_C1_SEEN
	p.resetSetAssembly()
}

func (p *dirParser) clearParsedEntry() {
	p.entry = Entry{}
	p.entryState = ENTRY_STATE_START
	p.remainingSC = 0
	p.resetSetAssembly()
}

// parseDir parses a single directory chunk that the caller cannot place on the
// image. Entries it yields carry no entry-set offset; see unlocatedChunk.
func (p *dirParser) parseDir(clusterdata []byte) []Entry {
	var entries []Entry
	p.resetDirParser()
	p.parseDirChunk(unlocatedChunk, clusterdata, &entries)
	return entries
}

// parseDeletedDirEntries carves file entry sets out of the cluster numbered
// cluster, which is expected to be unallocated.
//
// The entries it yields are addressed but not identified: cluster says where
// their records are, while the directory that listed them is gone, so they have
// no parent and no slot index that would mean anything. FileID refuses them for
// exactly that reason.
func (p *dirParser) parseDeletedDirEntries(cluster uint32, clusterdata []byte) []Entry {
	var entries []Entry
	p.resetDirParser()
	p.parentCluster = 0
	p.chunkCluster = cluster

	for offset := 0; offset+EXFAT_DIRRECORD_SIZE <= len(clusterdata); offset += EXFAT_DIRRECORD_SIZE {
		rec, ok := newDirRecordView(clusterdata, offset)
		if !ok {
			break
		}
		p.offset = offset
		p.dirtype = rec.typeByte()

		// An unused slot in free space is not the end of anything: carving reads
		// whole clusters, so it ends the set in progress and moves on.
		if p.dirtype == 0 {
			p.clearParsedEntry()
			continue
		}

		// Everything else that is not part of a file entry set means nothing
		// once its directory is gone, so what takeSetRecord declines is skipped.
		p.takeSetRecord(rec, &entries)
	}

	return entries
}

// parseDirChunk parses one chunk of a directory, read from the cluster numbered
// cluster, and reports whether the end of the directory was reached.
//
// Successive calls continue one directory, so the slot index keeps counting
// across the chunk boundary. It advances only on the path that runs off the end
// of the chunk, since the other two mean there is no next chunk to number.
func (p *dirParser) parseDirChunk(cluster uint32, clusterdata []byte, entries *[]Entry) bool {
	p.offset = 0
	p.chunkCluster = cluster

	for p.offset < len(clusterdata) {
		if clusterdata[p.offset] == 0 {
			p.cutOff("the end-of-directory record")
			return true
		}

		rec, ok := newDirRecordView(clusterdata, p.offset)
		if !ok {
			return true
		}

		p.dirtype = rec.typeByte()

		if p.takeSetRecord(rec, entries) {
			p.offset += EXFAT_DIRRECORD_SIZE
			continue
		}

		switch p.dirtype {
		case EXFAT_DIRRECORD_LABEL:
			// Validate volume label/no-label entry
			if p.v.validateVolLabelDentry(rec.data) {
				p.populateDirRecordLabel(rec)
			}
		case EXFAT_DIRRECORD_NOLABEL:
			p.entry.name = ""
		case EXFAT_DIRRECORD_BITMAP, EXFAT_DIRRECORD_UPCASE:
			if (p.dirtype == EXFAT_DIRRECORD_BITMAP && p.v.validateAllocBitmapDentry(rec.data)) ||
				(p.dirtype == EXFAT_DIRRECORD_UPCASE && p.v.validateUpcaseTableDentry(rec.data)) {
				p.populateRecordBitmapUpcase(rec)
				*entries = append(*entries, p.virtualEntry)
			}
		// These three records carry no content stream. They must be built from a
		// clean Entry rather than by patching the shared virtualEntry, which
		// still holds the cluster and length of whichever $BitMap or $UpCase
		// record was parsed before them.
		case EXFAT_DIRRECORD_VOLUME_GUID:
			p.virtualEntry = Entry{etype: p.dirtype, name: VOLUME_GUID}
			p.addressRecord(&p.virtualEntry)
			*entries = append(*entries, p.virtualEntry)
		case EXFAT_DIRRECORD_TEXFAT:
			p.virtualEntry = Entry{etype: p.dirtype, name: TEXFAT}
			p.addressRecord(&p.virtualEntry)
			*entries = append(*entries, p.virtualEntry)
		case EXFAT_DIRRECORD_ACT:
			p.virtualEntry = Entry{etype: p.dirtype, name: ACT}
			p.addressRecord(&p.virtualEntry)
			*entries = append(*entries, p.virtualEntry)
		}

		p.offset += EXFAT_DIRRECORD_SIZE
	}

	p.slotBase += uint32(len(clusterdata) / EXFAT_DIRRECORD_SIZE)
	return false
}

func (p *dirParser) populateDirRecordLabel(rec dirRecordView) {
	count := int(rec.byteAt(1))
	endOffset := 2 + count*2
	if endOffset > len(rec.data) {
		endOffset = len(rec.data)
	}
	p.out.volumeLabel = unicodeFromAscii(rec.bytes(2, endOffset), count)
	p.out.sawLabel = true
}

func (p *dirParser) populateRecordBitmapUpcase(rec dirRecordView) {
	entryCluster := rec.le32(20)
	dataLen := rec.le64(24)

	p.addressRecord(&p.virtualEntry)
	p.virtualEntry.etype = p.dirtype
	p.virtualEntry.dataLen = dataLen
	p.virtualEntry.entryCluster = entryCluster

	// no real dates/times
	p.virtualEntry.modified = 0
	p.virtualEntry.created = 0
	p.virtualEntry.accessed = 0
	p.virtualEntry.modified10ms = 0
	p.virtualEntry.created10ms = 0
	p.virtualEntry.modifiedUtcOffset = 0
	p.virtualEntry.createdUtcOffset = 0
	p.virtualEntry.accessedUtcOffset = 0
	p.virtualEntry.entryAttr = 0
	p.virtualEntry.secondaryCount = 0
	// The $BitMap and $UpCase records have no GeneralSecondaryFlags field at all -
	// their allocation is stated by the FirstCluster and DataLength in the record
	// itself, and they are ordinary cluster chains. So the flags here are the
	// library's statement about the stream rather than a quotation from it:
	// allocation possible, no contiguity claimed.
	p.virtualEntry.secondaryFlags = ALLOCATION_POSSIBLE_FLAG
	p.virtualEntry.isRegion = false
	p.virtualEntry.regionOffset = 0
	p.virtualEntry.validDataLen = dataLen

	switch p.dirtype {
	case EXFAT_DIRRECORD_BITMAP:
		p.virtualEntry.name = BITMAP
		p.out.bitmapEntry = p.virtualEntry
		p.out.sawBitmap = true
	case EXFAT_DIRRECORD_UPCASE:
		p.virtualEntry.name = UPCASE
		p.out.upcaseEntry = p.virtualEntry
		p.out.sawUpcase = true
	}
}

func (p *dirParser) populateDirRecordDel(rec dirRecordView) {
	p.addressRecord(&p.entry)
	p.entry.etype = p.dirtype
	p.entry.secondaryCount = uint32(rec.byteAt(1))
	p.entry.entryAttr = rec.le16(4)
	p.entry.created = rec.le32(8)
	p.entry.modified = rec.le32(12)
	p.entry.accessed = rec.le32(16)
	p.entry.created10ms = rec.byteAt(20)
	p.entry.modified10ms = rec.byteAt(21)
	// Without these the timestamps above are unanchored wall-clock readings.
	p.entry.createdUtcOffset = rec.byteAt(22)
	p.entry.modifiedUtcOffset = rec.byteAt(23)
	p.entry.accessedUtcOffset = rec.byteAt(24)
	p.remainingSC = int(p.entry.secondaryCount)
	// Both 0x85 (allocated) and 0x05 (deleted) begin a file entry set.
	if (p.dirtype & 0x7f) == EXFAT_DIRRECORD_DEL_FILEDIR {
		p.entryState = ENTRY_STATE_85_SEEN
	}
}

func (p *dirParser) populateDirRecordStreamSeen(rec dirRecordView) {
	p.entry.nameLen = rec.byteAt(3)
	p.entry.nameHash = rec.le16(4)
	p.entry.entryCluster = rec.le32(20)
	p.entry.dataLen = rec.le64(24)
	// ValidDataLength lives at offset 8 of the stream extension entry, not 24.
	// Reading it from 24 made it a duplicate of DataLength, which hides the
	// allocated-but-never-written tail that slack analysis depends on.
	p.entry.validDataLen = rec.le64(8)

	// Kept whole rather than decomposed into booleans: the two bits this library
	// interprets are reachable through Entry.IsContiguous and
	// Entry.AllocationPossible, and a bit it does not interpret survives into a
	// report instead of being dropped here.
	p.entry.secondaryFlags = rec.byteAt(1)
}
