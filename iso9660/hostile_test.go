package iso9660

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"reflect"
	"testing"
	"time"
)

// rec builds a directory record for name (one byte per character; "\x00"
// and "\x01" are "." and "..") at block loc.
func rec(name string, loc, size uint32, flags byte) []byte {
	n := 33 + len(name)
	n += n % 2
	r := make([]byte, n)
	r[0] = byte(n)
	putBoth32(r[2:], loc)
	putBoth32(r[10:], size)
	r[25] = flags
	r[32] = byte(len(name))
	copy(r[33:], name)
	return r
}

func putBoth32(b []byte, v uint32) {
	b[0], b[1], b[2], b[3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	b[4], b[5], b[6], b[7] = byte(v>>24), byte(v>>16), byte(v>>8), byte(v)
}

// hostileImage returns an image whose primary descriptor's root is the
// directory at block 20, holding records, followed by extra blocks.
func hostileImage(records [][]byte, extra ...[]byte) []byte {
	img := make([]byte, (21+len(extra))*sectorSize)
	pvd := img[16*sectorSize:]
	pvd[0] = vdPrimary
	copy(pvd[1:], "CD001")
	pvd[6] = 1
	pvd[128], pvd[129] = 0x00, 0x08 // 2048
	copy(pvd[156:], rec("\x00", 20, sectorSize, flagDirectory))
	term := img[17*sectorSize:]
	term[0] = vdTerminator
	copy(term[1:], "CD001")
	dir := append([][]byte{rec("\x00", 20, sectorSize, flagDirectory), rec("\x01", 20, sectorSize, flagDirectory)}, records...)
	off := 20 * sectorSize
	for _, r := range dir {
		off += copy(img[off:], r)
	}
	for i, b := range extra {
		copy(img[(21+i)*sectorSize:], b)
	}
	return img
}

func openHostile(t *testing.T, img []byte) *FS {
	t.Helper()
	f, err := Open(bytes.NewReader(img), int64(len(img)))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestDirectoryCycleIsCorrupt(t *testing.T) {
	// LOOP points back at the root directory.
	f := openHostile(t, hostileImage([][]byte{rec("LOOP", 20, sectorSize, flagDirectory)}))
	done := make(chan map[string]error, 1)
	go func() {
		errs := map[string]error{}
		_ = fs.WalkDir(f, ".", func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				errs[p] = err
			}
			return nil
		})
		done <- errs
	}()
	select {
	case errs := <-done:
		if err := errs["LOOP"]; !errors.Is(err, ErrCorrupt) {
			t.Errorf("WalkDir error at LOOP = %v, want ErrCorrupt (all: %v)", err, errs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WalkDir did not finish: cycle walked forever")
	}
}

func TestRecordCrossingSectorIsCorrupt(t *testing.T) {
	// The root claims two sectors. Filler records ("." and ".." take 68
	// bytes, then 7×254 and one 192) end 10 bytes before the first sector
	// does, where a 40-byte record starts.
	var fill [][]byte
	for i := range 7 {
		fill = append(fill, rec(string(rune('A'+i))+string(bytes.Repeat([]byte("X"), 219)), 21, 1, 0))
	}
	fill = append(fill, rec(string(bytes.Repeat([]byte("Y"), 158)), 21, 1, 0))
	img := hostileImage(fill, make([]byte, sectorSize))
	copy(img[16*sectorSize+156:], rec("\x00", 20, 2*sectorSize, flagDirectory))
	if img[21*sectorSize-10] != 0 || img[21*sectorSize-12] != 'Y' { // -11 is the record's padding
		t.Fatal("filler records don't end 10 bytes before the sector does")
	}
	copy(img[21*sectorSize-10:], []byte{40})
	if _, err := Open(bytes.NewReader(img), int64(len(img))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("err = %v, want ErrCorrupt", err)
	}
}

func TestNameOverrunIsCorrupt(t *testing.T) {
	r := rec("NAME", 21, 1, 0)
	r[32] = 200
	img := hostileImage([][]byte{r})
	if _, err := Open(bytes.NewReader(img), int64(len(img))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("err = %v, want ErrCorrupt", err)
	}
}

func TestHugeDirectoryIsCorrupt(t *testing.T) {
	f := openHostile(t, hostileImage([][]byte{rec("BIG", 21, 1<<31, flagDirectory)}))
	if _, err := fs.ReadDir(f, "BIG"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("err = %v, want ErrCorrupt", err)
	}
}

func TestExtentPastImageEndIsCorrupt(t *testing.T) {
	f := openHostile(t, hostileImage([][]byte{rec("FAR.BIN;1", 9999, 100, 0)}))
	_, err := fs.ReadFile(f, "FAR.BIN")
	if !errors.Is(err, ErrCorrupt) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want ErrCorrupt and io.ErrUnexpectedEOF", err)
	}
}

func TestBlockSizeUnsupported(t *testing.T) {
	img := hostileImage(nil)
	img[16*sectorSize+128], img[16*sectorSize+129] = 0x00, 0x02 // 512
	if _, err := Open(bytes.NewReader(img), int64(len(img))); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v, want ErrUnsupported", err)
	}
}

func TestRootNotDirectoryIsCorrupt(t *testing.T) {
	img := hostileImage(nil)
	img[16*sectorSize+156+25] = 0
	if _, err := Open(bytes.NewReader(img), int64(len(img))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("err = %v, want ErrCorrupt", err)
	}
}

func TestMissingTerminatorStillOpens(t *testing.T) {
	img := hostileImage(nil)
	clear(img[17*sectorSize : 18*sectorSize])
	if _, err := Open(bytes.NewReader(img), int64(len(img))); err != nil {
		t.Errorf("err = %v; the primary descriptor was read before the set ended", err)
	}
}

func TestInterleavedFileUnsupported(t *testing.T) {
	r := rec("IL.VOB;1", 21, 10, 0)
	r[26] = 1 // file unit size
	f := openHostile(t, hostileImage([][]byte{r}, []byte("0123456789")))
	if _, err := fs.Stat(f, "IL.VOB"); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if _, err := fs.ReadFile(f, "IL.VOB"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v, want ErrUnsupported", err)
	}
}

func TestReadDirSkipsUnusableNames(t *testing.T) {
	var records [][]byte
	for i, name := range []string{"", "a/b;1", "nul\x00x;1", "DUP;1", "GOOD;1", "DUP;1", "ASSOC;1", ".;1"} {
		flags := byte(0)
		if name == "ASSOC;1" {
			flags = flagAssociated
		}
		records = append(records, rec(name, uint32(21+i), 1, flags))
	}
	f := openHostile(t, hostileImage(records))
	ents, err := f.readDir(f.root)
	if err != nil {
		t.Fatal(err)
	}
	type nl struct {
		name string
		off  int64
	}
	var have []nl
	for _, e := range ents {
		have = append(have, nl{e.name, e.extents[0].off / sectorSize})
	}
	want := []nl{{"DUP", 24}, {"GOOD", 25}} // the first of the duplicates wins
	if !reflect.DeepEqual(have, want) {
		t.Errorf("readDir = %v, want %v", have, want)
	}
}

func TestCleanName(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		dir  bool
		want string
	}{
		{"VIDEO_TS.IFO;1", false, "VIDEO_TS.IFO"},
		{"README.;1", false, "README"},
		{"README.", false, "README"},
		{"NOVERSION", false, "NOVERSION"},
		{"ODD;X", false, "ODD;X"},
		{"VIDEO_TS", true, "VIDEO_TS"},
		{"DIR.;1", true, "DIR.;1"},
	} {
		if got := cleanName([]byte(tc.raw), false, tc.dir); got != tc.want {
			t.Errorf("cleanName(%q, dir=%v) = %q, want %q", tc.raw, tc.dir, got, tc.want)
		}
	}
	// Joliet names are big-endian UTF-16, surrogate pairs included.
	if got := cleanName([]byte{0, 'a', 0xD8, 0x3D, 0xDE, 0x00, 0, ';', 0, '1'}, true, false); got != "a😀" {
		t.Errorf("Joliet name = %q", got)
	}
}

func TestRecordTime(t *testing.T) {
	got := recordTime([]byte{110, 9, 17, 12, 30, 0, 0xF0}) // 2010-09-17 12:30 at UTC−4
	if want := time.Date(2010, 9, 17, 16, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("recordTime = %v, want %v", got, want)
	}
	if !recordTime(make([]byte, 7)).IsZero() {
		t.Error("all-zero date is not the zero time")
	}
}
