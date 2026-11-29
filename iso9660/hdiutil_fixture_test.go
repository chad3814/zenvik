package iso9660_test

import (
	"bytes"
	"io/fs"
	"testing"

	"github.com/chad3814/zenvik/iso9660"
)

// TestHdiutilFixture reads an image written by macOS hdiutil, an
// independent ISO 9660 and Joliet implementation, with no UDF (see
// scripts/gen-iso9660-fixtures.sh).
func TestHdiutilFixture(t *testing.T) {
	img, err := iso9660.OpenImage("testdata/hdiutil-joliet.iso")
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	if img.Label() != "ZENVIK_HDIUTIL" {
		t.Errorf("Label = %q", img.Label())
	}
	want := map[string][]byte{
		"VIDEO_TS/VIDEO_TS.IFO":        []byte("DVDVIDEO-VMG"),
		"VIDEO_TS/Mixed Case Name.txt": []byte("hello from hdiutil\n"),
		"VIDEO_TS/VTS_01_1.VOB":        bytes.Repeat([]byte("z"), 300000),
	}
	for name, data := range want {
		got, err := fs.ReadFile(img, name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%s: %d bytes, want %d", name, len(got), len(data))
		}
	}
	if fi, err := fs.Stat(img, "AUDIO_TS"); err != nil || !fi.IsDir() {
		t.Errorf("AUDIO_TS: %v", err)
	}
}
