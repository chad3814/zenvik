// Package source resolves a user-supplied path (a disc image, a folder containing BDMV or VIDEO_TS, a BDMV or VIDEO_TS folder, or a flattened BDMV folder) to a file tree whose root holds BDMV or VIDEO_TS.
package source

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/chad3814/zenvik/iso9660"
	"github.com/chad3814/zenvik/udf"
)

// ErrUnsupported reports a path that is not a Blu-ray or DVD image or folder.
var ErrUnsupported = errors.New("zenvik: unsupported source")

// Kind is the type of source.
type Kind int

// Source kinds.
const (
	ISO     Kind = 1
	BDMVDir Kind = 2
)

// VideoTSDir is a VIDEO_TS folder (or a folder that contains one).
const VideoTSDir Kind = 3

// FlatBDMVDir is a folder whose BDMV tree was flattened: the files of
// PLAYLIST, CLIPINF, STREAM and META/DL sit at its top level.
const FlatBDMVDir Kind = 4

// Format is the disc format.
type Format int

// Disc formats.
const (
	Bluray Format = 1
	DVD    Format = 2
)

func (f Format) String() string {
	switch f {
	case Bluray:
		return "Blu-ray"
	case DVD:
		return "DVD"
	}
	return "unknown"
}

func (k Kind) String() string {
	switch k {
	case ISO:
		return "ISO image"
	case BDMVDir:
		return "BDMV folder"
	case VideoTSDir:
		return "VIDEO_TS folder"
	case FlatBDMVDir:
		return "BDMV folder (flattened)"
	}
	return "unknown"
}

// Source is an opened disc file tree.
type Source struct {
	Kind    Kind
	Format  Format
	Path    string            // the ISO file, or the folder containing BDMV or VIDEO_TS
	Label   string            // the image's volume identifier, or the folder's name
	FS      fs.FS             // root contains BDMV/index.bdmv or <VideoTS>/VIDEO_TS.IFO
	Image   *udf.Image        // the opened UDF image (ISO only; nil for ISO 9660 without UDF)
	VideoTS string            // name of the VIDEO_TS directory in FS (DVD only)
	files   map[string]string // FlatBDMVDir: standard path → absolute real path
	close   func() error
}

// Files returns a FlatBDMVDir source's files: standard tree paths such as
// "BDMV/PLAYLIST/00001.mpls" mapped to the absolute paths of the real
// files. It returns nil for other kinds.
func (s *Source) Files() map[string]string {
	return maps.Clone(s.files)
}

// Close releases the source.
func (s *Source) Close() error {
	if s.close == nil {
		return nil
	}
	err := s.close()
	s.close = nil
	return err
}

// Open resolves path to a Blu-ray source.
func Open(path string) (*Source, error) {
	clean := filepath.Clean(path)
	st, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return openDir(clean)
	}
	return openImage(clean)
}

func openDir(dir string) (*Source, error) {
	root := dir
	switch {
	case filepath.Base(dir) == "BDMV" && isFile(filepath.Join(dir, "index.bdmv")):
		root = filepath.Dir(dir)
	case strings.EqualFold(filepath.Base(dir), "VIDEO_TS") && FindName(os.DirFS(dir), ".", "VIDEO_TS.IFO", false) != "":
		root = filepath.Dir(dir)
	}
	fsys := os.DirFS(root)
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	hasIndex := isFile(filepath.Join(root, "BDMV", "index.bdmv"))
	if hasIndex && isDir(filepath.Join(root, "BDMV", "PLAYLIST")) {
		return &Source{Kind: BDMVDir, Format: Bluray, Path: root, Label: filepath.Base(abs), FS: fsys}, nil
	}
	flat, err := flatFiles(root)
	if err != nil {
		return nil, err
	}
	if flat != nil {
		files := make(map[string]string, len(flat))
		for std, rel := range flat {
			files[std] = filepath.Join(abs, filepath.FromSlash(rel))
		}
		return &Source{Kind: FlatBDMVDir, Format: Bluray, Path: root, Label: filepath.Base(abs), FS: newFlatFS(root, flat), files: files}, nil
	}
	if hasIndex {
		return &Source{Kind: BDMVDir, Format: Bluray, Path: root, Label: filepath.Base(abs), FS: fsys}, nil
	}
	if vts := videoTSDir(fsys); vts != "" {
		return &Source{Kind: VideoTSDir, Format: DVD, Path: root, Label: filepath.Base(abs), FS: fsys, VideoTS: vts}, nil
	}
	return nil, explain(root)
}

// openImage opens a disc image: UDF, which pressed discs carry, or, for
// images some tools write without the UDF bridge, ISO 9660.
func openImage(name string) (*Source, error) {
	img, err := udf.OpenImage(name)
	switch {
	case errors.Is(err, udf.ErrNotUDF):
		return openISO9660(name)
	case errors.Is(err, udf.ErrUnsupported):
		return nil, fmt.Errorf("%w: %s: %w", ErrUnsupported, name, err)
	case err != nil:
		return nil, err
	}
	s := &Source{Kind: ISO, Path: name, Label: img.Label(), FS: img, Image: img, close: img.Close}
	return imageSource(s)
}

// openISO9660 opens an image that has no UDF volume as ISO 9660. Source.Image
// stays nil: it is the UDF image only.
func openISO9660(name string) (*Source, error) {
	img, err := iso9660.OpenImage(name)
	switch {
	case errors.Is(err, iso9660.ErrNotISO9660):
		return nil, fmt.Errorf("%w: %s is not a UDF or ISO 9660 disc image", ErrUnsupported, name)
	case errors.Is(err, iso9660.ErrUnsupported):
		return nil, fmt.Errorf("%w: %s: %w", ErrUnsupported, name, err)
	case err != nil:
		return nil, err
	}
	return imageSource(&Source{Kind: ISO, Path: name, Label: img.Label(), FS: img, close: img.Close})
}

// imageSource sets the format of opened image s from its tree, closing s
// if the tree holds neither a Blu-ray nor a DVD.
func imageSource(s *Source) (*Source, error) {
	_, err := fs.Stat(s.FS, "BDMV/index.bdmv")
	if err == nil {
		s.Format = Bluray
		return s, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		s.Close()
		return nil, err
	}
	if vts := videoTSDir(s.FS); vts != "" {
		s.Format, s.VideoTS = DVD, vts
		return s, nil
	}
	s.Close()
	return nil, explain(s.Path)
}

// explain builds the ErrUnsupported error for a tree that is neither a
// Blu-ray nor a DVD.
func explain(where string) error {
	return fmt.Errorf("%w: %s has no BDMV/index.bdmv or VIDEO_TS/VIDEO_TS.IFO", ErrUnsupported, where)
}

// videoTSDir returns the name of fsys's VIDEO_TS directory if it holds
// VIDEO_TS.IFO (both matched ignoring case), or "".
func videoTSDir(fsys fs.FS) string {
	d := FindName(fsys, ".", "VIDEO_TS", true)
	if d == "" || FindName(fsys, d, "VIDEO_TS.IFO", false) == "" {
		return ""
	}
	return d
}

// FindName returns the name of the entry of directory dir in fsys that
// equals name ignoring case, preferring an exact match, or "" if there is
// none or dir can't be read. wantDir selects directories (true) or
// non-directories (false). AppleDouble "._" entries never match.
func FindName(fsys fs.FS, dir, name string, wantDir bool) string {
	ents, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return ""
	}
	found := ""
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "._") || e.IsDir() != wantDir || !strings.EqualFold(n, name) {
			continue
		}
		if n == name {
			return n
		}
		if found == "" {
			found = n
		}
	}
	return found
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
