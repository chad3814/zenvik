// Package iso9660 reads ISO 9660 (ECMA-119) file systems, with Joliet
// names when the image has them, exposing them as a read-only io/fs.FS.
// Some tools write DVD-Video images with ISO 9660 alone, without the UDF
// bridge a pressed disc carries; this package reads those. It supports
// multi-extent files and extended attribute records (which it skips).
// Rock Ridge entries are ignored, and interleaved files can be listed but
// not read.
//
// Damaged input yields errors matching ErrCorrupt. In particular, a
// truncated image yields errors matching both ErrCorrupt and
// io.ErrUnexpectedEOF.
package iso9660

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Errors returned by Open and file operations; wrapped errors add detail.
var (
	ErrNotISO9660  = errors.New("iso9660: no ISO 9660 volume found")
	ErrCorrupt     = errors.New("iso9660: corrupt structure")
	ErrUnsupported = errors.New("iso9660: unsupported feature")
)

const (
	sectorSize = 2048
	firstVD    = 16  // the volume descriptor set starts at sector 16
	maxVDs     = 256 // descriptors read before giving up on a terminator

	vdPrimary       = 1
	vdSupplementary = 2
	vdTerminator    = 255
)

// FS is a read-only ISO 9660 file system. It implements io/fs.FS; files
// also implement io.ReaderAt and io.Seeker. An FS is safe for concurrent
// use if the underlying io.ReaderAt is.
type FS struct {
	r      io.ReaderAt
	size   int64
	joliet bool
	label  string
	root   *entry
}

// Open reads the ISO 9660 volume in r, an image of size bytes. It uses
// the Joliet directory tree when the image has one, and the primary tree
// otherwise.
func Open(r io.ReaderAt, size int64) (*FS, error) {
	f := &FS{r: r, size: size}
	var pvd, svd []byte
	for i := range maxVDs {
		d := make([]byte, sectorSize)
		if err := f.readFull(d, int64(firstVD+i)*sectorSize); err != nil {
			break
		}
		if string(d[1:6]) != "CD001" {
			break
		}
		if d[0] == vdTerminator {
			break
		}
		switch {
		case d[0] == vdPrimary && pvd == nil:
			pvd = d
		case d[0] == vdSupplementary && svd == nil && isJoliet(d):
			svd = d
		}
	}
	if pvd == nil {
		return nil, ErrNotISO9660
	}
	label := trimID(string(pvd[40:72]))
	vd := pvd
	if svd != nil {
		vd, f.joliet = svd, true
		if l := trimID(decodeUCS2(svd[40:72])); l != "" {
			label = l
		}
	}
	f.label = label
	if bs := le16(vd[128:]); bs != sectorSize {
		return nil, fmt.Errorf("%w: logical block size %d", ErrUnsupported, bs)
	}
	rec, err := parseRecord(vd[156:190], f.joliet)
	if err != nil {
		return nil, fmt.Errorf("root directory: %w", err)
	}
	if !rec.dir() {
		return nil, fmt.Errorf("%w: root directory record is not a directory", ErrCorrupt)
	}
	f.root = &entry{name: ".", dir: true, size: rec.length, modTime: rec.modTime,
		extents: []extent{{off: rec.dataOff(), length: rec.length}}}
	// Read the root now, so a damaged image fails here rather than
	// looking like an empty one.
	if _, err := f.readDir(f.root); err != nil {
		return nil, fmt.Errorf("root directory: %w", err)
	}
	return f, nil
}

// Label returns the volume identifier: the Joliet one when it is not
// empty, otherwise the primary one. Trailing spaces are removed.
func (f *FS) Label() string { return f.label }

// isJoliet reports whether supplementary descriptor d is a Joliet one:
// its escape sequences name UCS-2 level 1, 2 or 3.
func isJoliet(d []byte) bool {
	if d[7]&1 != 0 { // the escape sequences are not registered ones
		return false
	}
	esc := d[88:120]
	for _, lvl := range []byte{'@', 'C', 'E'} {
		if bytes.Contains(esc, []byte{'%', '/', lvl}) {
			return true
		}
	}
	return false
}

// trimID removes the space (and NUL) padding of an identifier field.
func trimID(s string) string { return strings.TrimRight(s, " \x00") }

func le16(b []byte) uint16 { return uint16(b[0]) | uint16(b[1])<<8 }

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// readFull reads len(p) bytes at off. A short read matches both
// ErrCorrupt and io.ErrUnexpectedEOF.
func (f *FS) readFull(p []byte, off int64) error {
	if off < 0 || off+int64(len(p)) > f.size {
		return fmt.Errorf("%w: %w: read of %d bytes at %d past the image end (%d bytes)",
			ErrCorrupt, io.ErrUnexpectedEOF, len(p), off, f.size)
	}
	n, err := f.r.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("%w: read at %d: %w", ErrCorrupt, off, err)
}
