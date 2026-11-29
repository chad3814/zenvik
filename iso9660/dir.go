package iso9660

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
)

// Directory record file flags (ECMA-119 9.1.6).
const (
	flagHidden      = 0x01
	flagDirectory   = 0x02
	flagAssociated  = 0x04
	flagMultiExtent = 0x80 // another record of the same file follows
)

// maxDirSize bounds the directory data read for one directory, so a
// corrupt length can't make readDir allocate gigabytes.
const maxDirSize = 64 << 20

// record is one parsed directory record.
type record struct {
	loc         uint32 // first logical block of the extent
	xarBlocks   uint8  // extended attribute record length, in blocks
	length      int64  // data length, in bytes
	flags       uint8
	interleaved bool
	modTime     time.Time
	name        string // decoded and cleaned; "" for "." and ".."
	self        bool   // the "." or ".." record
}

// dataOff is the image offset of the record's data, which follows its
// extended attribute record.
func (r record) dataOff() int64 { return (int64(r.loc) + int64(r.xarBlocks)) * sectorSize }

func (r record) dir() bool { return r.flags&flagDirectory != 0 }

// parseRecord decodes directory record b, which holds exactly one record
// (b[0] bytes long).
func parseRecord(b []byte, joliet bool) (record, error) {
	if len(b) < 34 || int(b[0]) > len(b) || b[0] < 34 {
		return record{}, fmt.Errorf("%w: directory record of %d bytes", ErrCorrupt, len(b))
	}
	b = b[:b[0]]
	nameLen := int(b[32])
	if 33+nameLen > len(b) {
		return record{}, fmt.Errorf("%w: directory record name of %d bytes overruns the record", ErrCorrupt, nameLen)
	}
	r := record{
		loc:         le32(b[2:]),
		xarBlocks:   b[1],
		length:      int64(le32(b[10:])),
		flags:       b[25],
		interleaved: b[26] != 0 || b[27] != 0,
		modTime:     recordTime(b[18:25]),
	}
	raw := b[33 : 33+nameLen]
	if nameLen == 1 && raw[0] <= 1 {
		r.self = true
		return r, nil
	}
	r.name = cleanName(raw, joliet, r.dir())
	return r, nil
}

// cleanName decodes a file identifier and removes what isn't part of the
// file's name: the ";1" version number and, for a file without an
// extension, the trailing "." separator.
func cleanName(raw []byte, joliet, dir bool) string {
	var name string
	if joliet {
		name = decodeUCS2(raw)
	} else {
		name = string(raw)
	}
	if dir {
		return name
	}
	if i := strings.LastIndexByte(name, ';'); i >= 0 && allDigits(name[i+1:]) {
		name = name[:i]
	}
	if strings.HasSuffix(name, ".") && len(name) > 1 {
		name = name[:len(name)-1]
	}
	return name
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// decodeUCS2 decodes big-endian UTF-16, the Joliet character set. An odd
// trailing byte is dropped.
func decodeUCS2(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(u))
}

// recordTime decodes a 7-byte directory record date: years since 1900,
// month, day, hour, minute, second, and the offset from UTC in 15-minute
// steps. An all-zero date is the zero time.
func recordTime(b []byte) time.Time {
	if b[0] == 0 && b[1] == 0 && b[2] == 0 {
		return time.Time{}
	}
	off := int(int8(b[6])) * 15 * 60
	return time.Date(1900+int(b[0]), time.Month(b[1]), int(b[2]), int(b[3]), int(b[4]), int(b[5]), 0,
		time.FixedZone("", off)).UTC()
}

// usableName reports whether a decoded name can appear in an io/fs path.
func usableName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.ContainsAny(n, "/\x00")
}

// readDir reads directory e's records and returns its entries in record
// order. Records of a multi-extent file are joined into one entry.
// Associated files, unusable names and later duplicates are skipped.
func (f *FS) readDir(e *entry) ([]*entry, error) {
	if e.size > maxDirSize {
		return nil, fmt.Errorf("%w: directory of %d bytes", ErrCorrupt, e.size)
	}
	data := make([]byte, e.size)
	if _, err := e.readAt(f, data, 0); err != nil {
		return nil, err
	}
	var out []*entry
	seen := map[string]bool{}
	var cur *entry // the multi-extent file still being joined
	for off := 0; off < len(data); {
		n := int(data[off])
		if n == 0 { // records don't cross sectors; the rest of this one is padding
			off = (off/sectorSize + 1) * sectorSize
			continue
		}
		if off+n > len(data) || off/sectorSize != (off+n-1)/sectorSize {
			return nil, fmt.Errorf("%w: directory record at %d crosses a sector", ErrCorrupt, off)
		}
		r, err := parseRecord(data[off:off+n], f.joliet)
		if err != nil {
			return nil, err
		}
		off += n
		if r.self || r.flags&flagAssociated != 0 {
			cur = nil
			continue
		}
		ext := extent{off: r.dataOff(), length: r.length}
		if cur != nil && cur.name == r.name && !r.dir() {
			cur.extents = append(cur.extents, ext)
			cur.size += r.length
			cur.interleaved = cur.interleaved || r.interleaved
			if r.flags&flagMultiExtent == 0 {
				cur = nil
			}
			continue
		}
		cur = nil
		if !usableName(r.name) || seen[r.name] {
			continue
		}
		seen[r.name] = true
		ent := &entry{name: r.name, dir: r.dir(), size: r.length, modTime: r.modTime,
			interleaved: r.interleaved, extents: []extent{ext}}
		out = append(out, ent)
		if r.flags&flagMultiExtent != 0 && !ent.dir {
			cur = ent
		}
	}
	return out, nil
}
