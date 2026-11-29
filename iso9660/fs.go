package iso9660

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

var errIsDir = errors.New("is a directory")

// Open implements fs.FS.
func (f *FS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	e, err := f.lookup(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return &file{fs: f, e: e, name: path.Base(name)}, nil
}

// lookup resolves a valid path. It tracks the directories resolved along
// the path so a directory cycle is reported as corruption rather than
// walked forever.
func (f *FS) lookup(name string) (*entry, error) {
	e := f.root
	if name == "." {
		return e, nil
	}
	seen := map[int64]bool{e.key(): true}
	for _, part := range strings.Split(name, "/") {
		if !e.dir {
			return nil, fs.ErrNotExist
		}
		ents, err := f.readDir(e)
		if err != nil {
			return nil, err
		}
		var next *entry
		for _, c := range ents {
			if c.name == part {
				next = c
				break
			}
		}
		if next == nil {
			return nil, fs.ErrNotExist
		}
		if next.dir {
			if seen[next.key()] {
				return nil, fmt.Errorf("%w: directory cycle at %q", ErrCorrupt, part)
			}
			seen[next.key()] = true
		}
		e = next
	}
	return e, nil
}

type file struct {
	fs     *FS
	e      *entry
	name   string
	off    int64
	ents   []fs.DirEntry
	loaded bool
	dirPos int
}

func (fl *file) Stat() (fs.FileInfo, error) { return &fileInfo{name: fl.name, e: fl.e}, nil }

func (fl *file) Close() error { return nil }

func (fl *file) Read(p []byte) (int, error) {
	if fl.e.dir {
		return 0, &fs.PathError{Op: "read", Path: fl.name, Err: errIsDir}
	}
	n, err := fl.e.readAt(fl.fs, p, fl.off)
	fl.off += int64(n)
	return n, err
}

func (fl *file) ReadAt(p []byte, off int64) (int, error) {
	if fl.e.dir {
		return 0, &fs.PathError{Op: "read", Path: fl.name, Err: errIsDir}
	}
	return fl.e.readAt(fl.fs, p, off)
}

func (fl *file) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += fl.off
	case io.SeekEnd:
		offset += fl.e.size
	default:
		return 0, &fs.PathError{Op: "seek", Path: fl.name, Err: fs.ErrInvalid}
	}
	if offset < 0 {
		return 0, &fs.PathError{Op: "seek", Path: fl.name, Err: fs.ErrInvalid}
	}
	fl.off = offset
	return offset, nil
}

// ReadDir implements fs.ReadDirFile; entries are sorted by name.
func (fl *file) ReadDir(n int) ([]fs.DirEntry, error) {
	if !fl.e.dir {
		return nil, &fs.PathError{Op: "readdir", Path: fl.name, Err: errors.New("not a directory")}
	}
	if !fl.loaded {
		ents, err := fl.fs.readDir(fl.e)
		if err != nil {
			return nil, &fs.PathError{Op: "readdir", Path: fl.name, Err: err}
		}
		for _, e := range ents {
			fl.ents = append(fl.ents, &dirEntry{e: e})
		}
		sort.Slice(fl.ents, func(i, j int) bool { return fl.ents[i].Name() < fl.ents[j].Name() })
		fl.loaded = true
	}
	rest := fl.ents[fl.dirPos:]
	if n <= 0 {
		fl.dirPos = len(fl.ents)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	rest = rest[:min(n, len(rest))]
	fl.dirPos += len(rest)
	return rest, nil
}

type dirEntry struct{ e *entry }

func (de *dirEntry) Name() string { return de.e.name }
func (de *dirEntry) IsDir() bool  { return de.e.dir }

func (de *dirEntry) Type() fs.FileMode {
	if de.e.dir {
		return fs.ModeDir
	}
	return 0
}

func (de *dirEntry) Info() (fs.FileInfo, error) { return &fileInfo{name: de.e.name, e: de.e}, nil }

func (de *dirEntry) String() string { return fs.FormatDirEntry(de) }

type fileInfo struct {
	name string
	e    *entry
}

func (fi *fileInfo) Name() string       { return fi.name }
func (fi *fileInfo) Size() int64        { return fi.e.size }
func (fi *fileInfo) ModTime() time.Time { return fi.e.modTime }
func (fi *fileInfo) IsDir() bool        { return fi.e.dir }
func (fi *fileInfo) Sys() any           { return nil }
func (fi *fileInfo) String() string     { return fs.FormatFileInfo(fi) }

func (fi *fileInfo) Mode() fs.FileMode {
	if fi.e.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
