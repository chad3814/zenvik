package iso9660

import (
	"fmt"
	"io"
	"time"
)

// extent is a contiguous run of a file's data in the image.
type extent struct {
	off    int64 // image byte offset
	length int64
}

// entry is a file or directory.
type entry struct {
	name        string
	dir         bool
	size        int64
	modTime     time.Time
	interleaved bool
	extents     []extent
}

// key identifies a directory by where its data is, for cycle detection.
func (e *entry) key() int64 { return e.extents[0].off }

// readAt reads file data at off. It reads until p is full or the file
// ends, returning io.EOF in the latter case as io.ReaderAt requires.
func (e *entry) readAt(fs *FS, p []byte, off int64) (int, error) {
	if e.interleaved {
		return 0, fmt.Errorf("%w: interleaved file", ErrUnsupported)
	}
	if off < 0 {
		return 0, fmt.Errorf("iso9660: negative offset %d", off)
	}
	if off >= e.size {
		return 0, io.EOF
	}
	want := min(int64(len(p)), e.size-off)
	n := int64(0)
	pos := int64(0) // file offset of the current extent
	for _, x := range e.extents {
		if n == want {
			break
		}
		end := pos + x.length
		if off+n < end {
			from := off + n - pos
			k := min(want-n, x.length-from)
			if err := fs.readFull(p[n:n+k], x.off+from); err != nil {
				return int(n), err
			}
			n += k
		}
		pos = end
	}
	if n < int64(len(p)) {
		return int(n), io.EOF
	}
	return int(n), nil
}
