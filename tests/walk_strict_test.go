package test

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/aoiflux/libxfat"
)

// mendBadDir gives the skip image's /baddir an ordinary end of chain, so the first
// thing a strict walk meets is whatever comes after it. Its first cluster ends
// with an end-of-directory record, so a one-cluster chain loses nothing.
func mendBadDir(image []byte) {
	setFatEntry(image, skBad, 0xffffffff)
}

// pointFarDirAtEmpty makes /fardir name /empty's cluster, turning a directory
// with no data into a revisit, which a strict walk tolerates.
func pointFarDirAtEmpty(t *testing.T, image []byte) {
	stream := findSet(t, heapCluster(image, sfRootCluster), "fardir")[32:64]
	binary.LittleEndian.PutUint32(stream[20:24], skEmpty)
	binary.LittleEndian.PutUint64(stream[24:32], sfClusterSize)
}

// renameBlankDir gives the blank-named directory a readable name, so ReadDir no
// longer declines it.
func renameBlankDir(t *testing.T, image []byte) {
	name := findSet(t, heapCluster(image, sfRootCluster), skBlankName)[64:96]
	for i, unit := range []uint16{'x', 'y', 'z'} {
		binary.LittleEndian.PutUint16(name[2+i*2:4+i*2], unit)
	}
}

// TestWalkStopOnReadErrorRefusesEveryLiveOmission is XFAT-6. StopOnReadError is the
// option a caller sets to be told when a walk did not deliver the whole live tree,
// yet until v1.5.0 it aborted only on an unreadable directory. A partial read, a
// blank-named directory and a directory naming no cluster were reported to OnSkip
// if there was one and otherwise passed over, and the walk returned nil. Every one
// of them now stops the walk with a *SkipError naming what was not delivered.
func TestWalkStopOnReadErrorRefusesEveryLiveOmission(t *testing.T) {
	cases := []struct {
		name   string
		image  func(t *testing.T) []byte
		path   string
		reason libxfat.SkipReason
		cause  error // nil: the omission has no underlying error
		// last is the last path the walk callback was handed: the omission's own
		// entry, or nothing at all for the root's dropped set.
		last string
	}{
		{
			name:   "read error",
			image:  buildSkipImage,
			path:   "/baddir",
			reason: libxfat.SkipReadError,
			cause:  libxfat.ErrBadCluster,
			last:   "/baddir",
		},
		{
			name: "invalid cluster",
			image: func(t *testing.T) []byte {
				image := buildSkipImage(t)
				mendBadDir(image)
				return image
			},
			path:   "/fardir",
			reason: libxfat.SkipInvalidCluster,
			last:   "/fardir",
		},
		{
			name: "blank name",
			image: func(t *testing.T) []byte {
				image := buildSkipImage(t)
				mendBadDir(image)
				pointFarDirAtEmpty(t, image)
				return image
			},
			path:   "/" + skBlankName,
			reason: libxfat.SkipReadError,
			cause:  libxfat.ErrInvalidEntry,
			last:   "/" + skBlankName,
		},
		{
			name:   "partial read on a cluster boundary",
			image:  buildTruncatedImage,
			path:   "/tail",
			reason: libxfat.SkipPartialRead,
			cause:  io.EOF,
			last:   "/tail",
		},
		{
			name: "partial read inside a cluster",
			image: func(t *testing.T) []byte {
				return buildStraddleImage(t, straddleHalf, straddleContiguous)
			},
			path:   "/tail",
			reason: libxfat.SkipPartialRead,
			cause:  io.ErrUnexpectedEOF,
			last:   "/tail",
		},
		{
			name:   "partial read of a short chain",
			image:  buildShortChainImage,
			path:   "/shortchain",
			reason: libxfat.SkipPartialRead,
			cause:  libxfat.ErrTruncatedChain,
			last:   "/shortchain",
		},
		{
			name: "dropped entry set",
			image: func(t *testing.T) []byte {
				image, _ := buildDropImage(t)
				return image
			},
			path:   "/",
			reason: libxfat.SkipEntrySetDropped,
			cause:  libxfat.ErrEntrySetDropped,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := openSkipImage(t, tc.image(t))

			var paths []string
			err := fs.WalkWithOptions(context.Background(), libxfat.WalkOptions{
				StopOnReadError: true,
				// Exempt omissions on the way are still reported; the refused one
				// is not, because the walk stopped rather than skipping it.
				OnSkip: func(path string, _ libxfat.Entry, reason libxfat.SkipReason, _ error) error {
					if path == tc.path && reason == tc.reason {
						t.Errorf("OnSkip(%q, %s) ran for the omission the walk should refuse", path, reason)
					}
					return nil
				},
			}, func(path string, _ uint32, _ libxfat.Entry) error {
				paths = append(paths, path)
				return nil
			})

			var skipErr *libxfat.SkipError
			if !errors.As(err, &skipErr) {
				t.Fatalf("WalkWithOptions = %v, want a *SkipError", err)
			}
			if skipErr.Path != tc.path || skipErr.Reason != tc.reason {
				t.Errorf("SkipError names %q (%s), want %q (%s)", skipErr.Path, skipErr.Reason, tc.path, tc.reason)
			}
			if !errors.Is(err, libxfat.ErrWalkIncomplete) {
				t.Errorf("%v does not match ErrWalkIncomplete", err)
			}
			switch {
			case tc.cause == nil && skipErr.Err != nil:
				t.Errorf("SkipError carries %v; this omission has no underlying error", skipErr.Err)
			case tc.cause != nil && !errors.Is(err, tc.cause):
				t.Errorf("%v does not unwrap to %v", err, tc.cause)
			}

			last := ""
			if len(paths) > 0 {
				last = paths[len(paths)-1]
			}
			if last != tc.last {
				t.Errorf("the walk's last callback was %q, want %q: it must stop at the omission", last, tc.last)
			}
		})
	}
}

// TestWalkStopOnReadErrorToleratesExemptions holds the other half of the strict
// contract: what a valid volume produces, or what the caller asked for, is reported
// to OnSkip and does not stop the walk. A revisit is a cross-link whose target was
// delivered under its first path; a MaxDepth the caller chose is the caller's own
// truncation; and a deleted directory's lost children were never live.
func TestWalkStopOnReadErrorToleratesExemptions(t *testing.T) {
	image := buildSkipImage(t)
	mendBadDir(image)
	pointFarDirAtEmpty(t, image)
	renameBlankDir(t, image)
	fs := openSkipImage(t, image)

	exempt := []libxfat.SkipReason{
		libxfat.SkipRevisit,
		libxfat.SkipDepthLimit,
		libxfat.SkipDeletedUnrecoverable,
		libxfat.SkipPartialRead,
	}

	for _, maxDepth := range []int{0, 2} {
		_, skips := collectWalkAndSkips(t, fs, libxfat.WalkOptions{
			StopOnReadError:           true,
			IncludeDeleted:            true,
			DescendDeletedDirectories: true,
			MaxDepth:                  maxDepth,
		})

		seen := map[libxfat.SkipReason]bool{}
		for _, s := range skips {
			seen[s.reason] = true
			if !slices.Contains(exempt, s.reason) {
				t.Errorf("MaxDepth %d: %s %q reported, but no live omission should remain", maxDepth, s.reason, s.path)
			}
			if s.reason == libxfat.SkipPartialRead && !s.entry.IsDeleted() {
				t.Errorf("MaxDepth %d: a live partial read of %q was tolerated", maxDepth, s.path)
			}
		}
		for _, reason := range []libxfat.SkipReason{libxfat.SkipRevisit, libxfat.SkipDeletedUnrecoverable, libxfat.SkipPartialRead} {
			if !seen[reason] {
				t.Errorf("MaxDepth %d: no %s was reported; the fixture no longer exercises it", maxDepth, reason)
			}
		}
		if maxDepth > 0 && !seen[libxfat.SkipDepthLimit] {
			t.Errorf("MaxDepth %d: no depth-limit skip was reported", maxDepth)
		}
	}
}
