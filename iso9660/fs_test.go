package iso9660_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"
	"time"

	"github.com/chad3814/zenvik/internal/testdisc/isoimage"
	"github.com/chad3814/zenvik/internal/testdisc/udfimage"
	"github.com/chad3814/zenvik/iso9660"
)

var sample = map[string]isoimage.File{
	"VIDEO_TS/VIDEO_TS.IFO": {Data: []byte("DVDVIDEO-VMG")},
	"VIDEO_TS/VIDEO_TS.BUP": {Data: []byte("DVDVIDEO-VMG")},
	"VIDEO_TS/VTS_01_0.IFO": {Data: bytes.Repeat([]byte("v"), 5000)},
	"VIDEO_TS/VTS_01_1.VOB": {Data: pattern(5*2048 + 77)},
	"AUDIO_TS/EMPTY":        {},
	"DEEP/A/B/C/leaf.txt":   {Data: []byte("leaf")},
}

// pattern returns n bytes that differ from one sector to the next, so a
// read from the wrong place doesn't match.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i/2048*7 + i%251)
	}
	return b
}

// layouts are the image shapes every reader test runs against. Primary
// names are uppercase, so the primary layouts list the uppercased paths.
var layouts = []struct {
	name   string
	opt    isoimage.Options
	joliet bool
}{
	{"primary", isoimage.Options{Label: "ZENVIK"}, false},
	{"joliet", isoimage.Options{Label: "Zenvik", Joliet: true}, true},
	{"multi-extent", isoimage.Options{Label: "Zenvik", Joliet: true, MaxExtent: 2 * 2048}, true},
	{"xar", isoimage.Options{Label: "ZENVIK", XARBlocks: 1}, false},
}

func buildImage(t *testing.T, files map[string]isoimage.File, opt isoimage.Options) []byte {
	t.Helper()
	img, err := isoimage.Build(files, opt)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func openImage(t *testing.T, img []byte) *iso9660.FS {
	t.Helper()
	fsys, err := iso9660.Open(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		t.Fatal(err)
	}
	return fsys
}

// wantName is the name a layout shows for path p.
func wantName(p string, joliet bool) string {
	if joliet {
		return p
	}
	return upper(p)
}

func upper(s string) string { return string(bytes.ToUpper([]byte(s))) }

func TestFSConformance(t *testing.T) {
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			fsys := openImage(t, buildImage(t, sample, l.opt))
			var names []string
			for n := range sample {
				names = append(names, wantName(n, l.joliet))
			}
			if err := fstest.TestFS(fsys, names...); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFSContents(t *testing.T) {
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			fsys := openImage(t, buildImage(t, sample, l.opt))
			for name, f := range sample {
				got, err := fs.ReadFile(fsys, wantName(name, l.joliet))
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if !bytes.Equal(got, f.Data) {
					t.Errorf("%s: contents differ (%d bytes, want %d)", name, len(got), len(f.Data))
				}
			}
		})
	}
}

func TestJolietKeepsCase(t *testing.T) {
	files := map[string]isoimage.File{"Video_TS/Mixed Case.txt": {Data: []byte("x")}, "noext": {Data: []byte("y")}}
	fsys := openImage(t, buildImage(t, files, isoimage.Options{Joliet: true}))
	if _, err := fs.Stat(fsys, "Video_TS/Mixed Case.txt"); err != nil {
		t.Error(err)
	}
	prim := openImage(t, buildImage(t, files, isoimage.Options{}))
	ents, err := fs.ReadDir(prim, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	// "NOEXT.;1" loses its version and trailing dot.
	if want := []string{"NOEXT", "VIDEO_TS"}; !reflect.DeepEqual(names, want) {
		t.Errorf("primary root = %v, want %v", names, want)
	}
}

func TestLabel(t *testing.T) {
	for _, tc := range []struct {
		opt  isoimage.Options
		want string
	}{
		{isoimage.Options{Label: "ev-sic"}, "EV-SIC"},
		{isoimage.Options{Label: "ev-sic", Joliet: true}, "ev-sic"},
		{isoimage.Options{PVDLabel: "PRIMARY", Joliet: true}, "PRIMARY"}, // empty Joliet label
		{isoimage.Options{}, ""},
	} {
		fsys := openImage(t, buildImage(t, sample, tc.opt))
		if got := fsys.Label(); got != tc.want {
			t.Errorf("%+v: Label = %q, want %q", tc.opt, got, tc.want)
		}
	}
}

func TestStat(t *testing.T) {
	fsys := openImage(t, buildImage(t, sample, isoimage.Options{Joliet: true}))
	fi, err := fs.Stat(fsys, "VIDEO_TS/VTS_01_1.VOB")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() != 5*2048+77 || fi.IsDir() || fi.Mode() != 0o444 {
		t.Errorf("Stat = size %d dir %v mode %v", fi.Size(), fi.IsDir(), fi.Mode())
	}
	if want := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC); !fi.ModTime().Equal(want) {
		t.Errorf("ModTime = %v, want %v", fi.ModTime(), want)
	}
	di, err := fs.Stat(fsys, "VIDEO_TS")
	if err != nil {
		t.Fatal(err)
	}
	if !di.IsDir() || di.Mode() != fs.ModeDir|0o555 {
		t.Errorf("dir Stat = dir %v mode %v", di.IsDir(), di.Mode())
	}
}

func TestReadAtAndSeek(t *testing.T) {
	data := sample["VIDEO_TS/VTS_01_1.VOB"].Data
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			fsys := openImage(t, buildImage(t, sample, l.opt))
			f, err := fsys.Open(wantName("VIDEO_TS/VTS_01_1.VOB", l.joliet))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			ra := f.(io.ReaderAt)
			// Across the boundary between two extents in the multi-extent layout.
			buf := make([]byte, 300)
			if n, err := ra.ReadAt(buf, 2*2048-150); err != nil || n != 300 || !bytes.Equal(buf, data[2*2048-150:2*2048+150]) {
				t.Errorf("ReadAt across extents: n=%d err=%v", n, err)
			}
			// Past the end.
			n, err := ra.ReadAt(buf, int64(len(data))-10)
			if n != 10 || !errors.Is(err, io.EOF) || !bytes.Equal(buf[:10], data[len(data)-10:]) {
				t.Errorf("ReadAt at end: n=%d err=%v", n, err)
			}
			if _, err := ra.ReadAt(buf, int64(len(data))); !errors.Is(err, io.EOF) {
				t.Errorf("ReadAt past end err = %v, want io.EOF", err)
			}
			sk := f.(io.Seeker)
			if pos, err := sk.Seek(-20, io.SeekEnd); err != nil || pos != int64(len(data))-20 {
				t.Fatalf("Seek = %d, %v", pos, err)
			}
			rest, err := io.ReadAll(f)
			if err != nil || !bytes.Equal(rest, data[len(data)-20:]) {
				t.Errorf("read after seek: %d bytes, %v", len(rest), err)
			}
			if _, err := sk.Seek(-1, io.SeekStart); err == nil {
				t.Error("Seek before start succeeded")
			}
		})
	}
}

func TestDirectoryReadIsError(t *testing.T) {
	fsys := openImage(t, buildImage(t, sample, isoimage.Options{Joliet: true}))
	f, err := fsys.Open("VIDEO_TS")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Read(make([]byte, 1)); err == nil {
		t.Error("Read of a directory succeeded")
	}
}

func TestNotISO9660(t *testing.T) {
	udf, err := udfimage.Build(map[string]udfimage.File{"BDMV/index.bdmv": {Data: []byte("INDX")}},
		udfimage.Options{Revision: 0x0102})
	if err != nil {
		t.Fatal(err)
	}
	for name, img := range map[string][]byte{
		"empty": nil,
		"zeros": make([]byte, 40*2048),
		"udf":   udf,
	} {
		if _, err := iso9660.Open(bytes.NewReader(img), int64(len(img))); !errors.Is(err, iso9660.ErrNotISO9660) {
			t.Errorf("%s: err = %v, want ErrNotISO9660", name, err)
		}
	}
}

func TestTruncatedImage(t *testing.T) {
	img := buildImage(t, sample, isoimage.Options{Joliet: true})
	fsys := openImage(t, img[:len(img)-2048])
	_, err := fs.ReadFile(fsys, "VIDEO_TS/VTS_01_1.VOB")
	if !errors.Is(err, iso9660.ErrCorrupt) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want ErrCorrupt and io.ErrUnexpectedEOF", err)
	}
}

func TestOpenUnreadableRootIsCorrupt(t *testing.T) {
	img := buildImage(t, sample, isoimage.Options{Joliet: true})
	img = img[:19*2048] // the descriptors, without the directories
	_, err := iso9660.Open(bytes.NewReader(img), int64(len(img)))
	if !errors.Is(err, iso9660.ErrCorrupt) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want ErrCorrupt and io.ErrUnexpectedEOF", err)
	}
}

func TestOpenImage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disc.iso")
	if err := os.WriteFile(p, buildImage(t, sample, isoimage.Options{Label: "Disc", Joliet: true}), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := iso9660.OpenImage(p)
	if err != nil {
		t.Fatal(err)
	}
	if img.Label() != "Disc" {
		t.Errorf("Label = %q", img.Label())
	}
	if _, err := fs.ReadFile(img, "VIDEO_TS/VIDEO_TS.IFO"); err != nil {
		t.Error(err)
	}
	if err := img.Close(); err != nil {
		t.Error(err)
	}
	if _, err := iso9660.OpenImage(filepath.Join(t.TempDir(), "missing.iso")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing image err = %v", err)
	}
}
