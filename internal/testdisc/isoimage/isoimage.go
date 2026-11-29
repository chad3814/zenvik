// Package isoimage builds small ISO 9660 (ECMA-119) disc images in memory
// for tests: a primary volume descriptor with level-2-style uppercase
// names, optionally a Joliet supplementary descriptor with the names as
// given, both little- and big-endian path tables, and file data shared
// by both directory trees. It is written independently of the iso9660
// reader so reader tests do not share the reader's assumptions.
package isoimage

import (
	"encoding/binary"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"unicode/utf16"
)

const sector = 2048

// File is the content of one regular file in the image.
type File struct {
	Data []byte
}

// Options control the image layout.
type Options struct {
	// Label is the volume identifier of the Joliet descriptor and, unless
	// PVDLabel is set, of the primary one (uppercased there).
	Label string
	// PVDLabel, when non-empty, is written to the primary descriptor
	// instead of Label.
	PVDLabel string
	// Joliet adds a Joliet supplementary volume descriptor and directory
	// tree that keep the names' case.
	Joliet bool
	// MaxExtent, when non-zero, splits each file into multi-extent
	// records of at most that many bytes (rounded down to whole
	// sectors), the way large files are written.
	MaxExtent int
	// XARBlocks reserves that many blocks of extended attribute record
	// before each file's data and records the length in its entries.
	XARBlocks uint8
}

type node struct {
	name     string
	dir      bool
	data     []byte
	parent   *node
	children []*node
	num      int // directory number in path table order (1 is the root)
	dirLoc   [2]uint32
	dirSize  [2]uint32
	dataLoc  uint32 // first block of the XAR, or of the data without one
	chunks   []int  // multi-extent record lengths
	chunkLoc []uint32
}

// tree indexes: 0 is the primary tree, 1 the Joliet tree.
const (
	primary = 0
	joliet  = 1
)

// Build returns an image holding files, keyed by slash-separated paths.
// Parent directories are created as needed.
func Build(files map[string]File, opt Options) ([]byte, error) {
	root := &node{dir: true}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if !fs.ValidPath(p) || p == "." {
			return nil, fmt.Errorf("isoimage: invalid path %q", p)
		}
		parts := strings.Split(p, "/")
		cur := root
		for i, part := range parts {
			c := cur.child(part)
			if c == nil {
				c = &node{name: part, dir: i < len(parts)-1, parent: cur}
				cur.children = append(cur.children, c)
			}
			cur = c
		}
		if cur.dir {
			return nil, fmt.Errorf("isoimage: %q is both a file and a directory", p)
		}
		cur.data = files[p].Data
	}
	dirs := bfs(root)
	for i, d := range dirs {
		d.num = i + 1
	}
	trees := []int{primary}
	if opt.Joliet {
		trees = append(trees, joliet)
	}

	// Layout: system area, descriptors, path tables, directories, data.
	next := uint32(18) // the primary descriptor at 16, the terminator after it
	if opt.Joliet {
		next++ // the Joliet descriptor
	}
	var ptLoc [2][2]uint32 // [tree][L, M]
	var ptSize [2]uint32
	for _, t := range trees {
		ptSize[t] = uint32(len(pathTable(dirs, t, false)))
		for k := range 2 {
			ptLoc[t][k] = next
			next += sectors(int(ptSize[t]))
		}
	}
	for _, n := range filesOf(root) { // directory lengths depend on the record count
		n.chunks = split(len(n.data), opt.MaxExtent)
	}
	for _, t := range trees {
		for _, d := range dirs {
			d.dirSize[t] = sectors(dirLen(d, t, opt)) * sector
			d.dirLoc[t] = next
			next += d.dirSize[t] / sector
		}
	}
	for _, n := range filesOf(root) {
		n.dataLoc = next
		next += uint32(opt.XARBlocks)
		for _, c := range n.chunks {
			n.chunkLoc = append(n.chunkLoc, next)
			next += sectors(c)
		}
	}
	total := next

	img := make([]byte, int(total)*sector)
	pvdLabel := opt.PVDLabel
	if pvdLabel == "" {
		pvdLabel = strings.ToUpper(opt.Label)
	}
	writeVD(img[16*sector:], 1, total, pvdLabel, ptSize[primary], ptLoc[primary], root, primary)
	vd := 17
	if opt.Joliet {
		writeVD(img[17*sector:], 2, total, opt.Label, ptSize[joliet], ptLoc[joliet], root, joliet)
		vd++
	}
	t := img[vd*sector:]
	t[0] = 255
	copy(t[1:], "CD001")
	t[6] = 1
	for _, tr := range trees {
		copy(img[int(ptLoc[tr][0])*sector:], pathTable(dirs, tr, false))
		copy(img[int(ptLoc[tr][1])*sector:], pathTable(dirs, tr, true))
		for _, d := range dirs {
			writeDir(img[int(d.dirLoc[tr])*sector:], d, tr, opt)
		}
	}
	for _, n := range filesOf(root) {
		rest := n.data
		for i, c := range n.chunks {
			copy(img[int(n.chunkLoc[i])*sector:], rest[:c])
			rest = rest[c:]
		}
	}
	return img, nil
}

func (n *node) child(name string) *node {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// bfs lists the directories in path table order: by level, then by
// parent number, then by identifier.
func bfs(root *node) []*node {
	out := []*node{root}
	for i := 0; i < len(out); i++ {
		sub := []*node{}
		for _, c := range out[i].children {
			if c.dir {
				sub = append(sub, c)
			}
		}
		sort.Slice(sub, func(a, b int) bool { return sub[a].name < sub[b].name })
		out = append(out, sub...)
	}
	return out
}

func filesOf(root *node) []*node {
	var out []*node
	var walk func(*node)
	walk = func(n *node) {
		kids := sorted(n)
		for _, c := range kids {
			if c.dir {
				walk(c)
			} else {
				out = append(out, c)
			}
		}
	}
	walk(root)
	return out
}

func sorted(n *node) []*node {
	kids := append([]*node(nil), n.children...)
	sort.Slice(kids, func(a, b int) bool { return kids[a].name < kids[b].name })
	return kids
}

// split returns the extent lengths of a file of size bytes.
func split(size, maxExtent int) []int {
	if maxExtent <= 0 {
		return []int{size}
	}
	step := max(maxExtent/sector*sector, sector)
	var out []int
	for size > step {
		out = append(out, step)
		size -= step
	}
	return append(out, size)
}

func sectors(n int) uint32 { return uint32((n + sector - 1) / sector) }

// ident returns the file identifier of n in tree t.
func ident(n *node, t int) []byte {
	if t == joliet {
		name := n.name
		if !n.dir {
			name += ";1"
		}
		return ucs2(name)
	}
	name := strings.ToUpper(n.name)
	if !n.dir {
		if !strings.Contains(name, ".") {
			name += "."
		}
		name += ";1"
	}
	return []byte(name)
}

func ucs2(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.BigEndian.PutUint16(b[2*i:], c)
	}
	return b
}

func recLen(id []byte) int {
	n := 33 + len(id)
	return n + n%2
}

// records returns directory d's records in tree t: ".", "..", then its
// children by identifier, a multi-extent file as one record per extent.
func records(d *node, t int, opt Options) [][]byte {
	parent := d.parent
	if parent == nil {
		parent = d
	}
	out := [][]byte{
		record([]byte{0}, d.dirLoc[t], d.dirSize[t], 0x02, 0),
		record([]byte{1}, parent.dirLoc[t], parent.dirSize[t], 0x02, 0),
	}
	kids := sorted(d)
	sort.SliceStable(kids, func(a, b int) bool { return string(ident(kids[a], t)) < string(ident(kids[b], t)) })
	for _, c := range kids {
		id := ident(c, t)
		if c.dir {
			out = append(out, record(id, c.dirLoc[t], c.dirSize[t], 0x02, 0))
			continue
		}
		for i, length := range c.chunks {
			flags := byte(0)
			if i < len(c.chunks)-1 {
				flags = 0x80
			}
			loc, xar := uint32(0), uint8(0)
			if i < len(c.chunkLoc) { // still 0 while Build sizes directories
				loc = c.chunkLoc[i]
			}
			if i == 0 && opt.XARBlocks > 0 {
				loc, xar = c.dataLoc, opt.XARBlocks
			}
			out = append(out, record(id, loc, uint32(length), flags, xar))
		}
	}
	return out
}

func record(id []byte, loc, size uint32, flags, xar byte) []byte {
	r := make([]byte, recLen(id))
	r[0] = byte(len(r))
	r[1] = xar
	both32(r[2:], loc)
	both32(r[10:], size)
	copy(r[18:], []byte{126, 10, 1, 12, 0, 0, 0}) // 2026-10-01 12:00:00 UTC
	r[25] = flags
	both16(r[28:], 1)
	r[32] = byte(len(id))
	copy(r[33:], id)
	return r
}

// dirLen is the length of directory d's records in tree t, with records
// moved to the next sector rather than crossing one.
func dirLen(d *node, t int, opt Options) int {
	pos := 0
	for _, r := range records(d, t, opt) {
		if pos%sector+len(r) > sector {
			pos = (pos/sector + 1) * sector
		}
		pos += len(r)
	}
	return pos
}

func writeDir(b []byte, d *node, t int, opt Options) {
	pos := 0
	for _, r := range records(d, t, opt) {
		if pos%sector+len(r) > sector {
			pos = (pos/sector + 1) * sector
		}
		copy(b[pos:], r)
		pos += len(r)
	}
}

func pathTable(dirs []*node, t int, bigEndian bool) []byte {
	var out []byte
	for _, d := range dirs {
		id := []byte{0}
		parent := 1
		if d.parent != nil {
			id = ident(d, t)
			parent = d.parent.num
		}
		r := make([]byte, 8+len(id)+len(id)%2)
		r[0] = byte(len(id))
		if bigEndian {
			binary.BigEndian.PutUint32(r[2:], d.dirLoc[t])
			binary.BigEndian.PutUint16(r[6:], uint16(parent))
		} else {
			binary.LittleEndian.PutUint32(r[2:], d.dirLoc[t])
			binary.LittleEndian.PutUint16(r[6:], uint16(parent))
		}
		copy(r[8:], id)
		out = append(out, r...)
	}
	return out
}

func writeVD(b []byte, typ byte, total uint32, label string, ptSize uint32, ptLoc [2]uint32, root *node, t int) {
	b[0] = typ
	copy(b[1:], "CD001")
	b[6] = 1
	if t == joliet {
		pad16(b[8:40], "ZENVIK")
		pad16(b[40:72], label)
		copy(b[88:], "%/E")
		pad16(b[190:318], "")
		pad16(b[318:446], "")
		pad16(b[446:574], "")
		pad16(b[574:702], "")
		pad16(b[702:739], "")
		pad16(b[739:776], "")
		pad16(b[776:813], "")
	} else {
		pad(b[8:40], "ZENVIK")
		pad(b[40:72], label)
		pad(b[190:813], "")
	}
	both32(b[80:], total)
	both16(b[120:], 1)
	both16(b[124:], 1)
	both16(b[128:], sector)
	both32(b[132:], ptSize)
	binary.LittleEndian.PutUint32(b[140:], ptLoc[0])
	binary.BigEndian.PutUint32(b[148:], ptLoc[1])
	copy(b[156:], record([]byte{0}, root.dirLoc[t], root.dirSize[t], 0x02, 0))
	for _, off := range []int{813, 830, 864} {
		copy(b[off:], "2026100112000000")
	}
	copy(b[847:], "0000000000000000")
	b[881] = 1
}

func pad(b []byte, s string) {
	for i := range b {
		b[i] = ' '
	}
	copy(b, s)
}

// pad16 fills b with UCS-2 spaces and writes s at its start.
func pad16(b []byte, s string) {
	for i := 0; i+1 < len(b); i += 2 {
		b[i], b[i+1] = 0, ' '
	}
	copy(b, ucs2(s))
}

func both16(b []byte, v uint16) {
	binary.LittleEndian.PutUint16(b, v)
	binary.BigEndian.PutUint16(b[2:], v)
}

func both32(b []byte, v uint32) {
	binary.LittleEndian.PutUint32(b, v)
	binary.BigEndian.PutUint32(b[4:], v)
}
