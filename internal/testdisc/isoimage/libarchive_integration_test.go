//go:build integration

package isoimage

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLibarchiveReads checks the writer against libarchive's ISO 9660
// reader (bsdtar), which, unlike macOS's cd9660, joins multi-extent files.
// libarchive ignores extended attribute records (it reads a file from the
// start of its extent), so XARBlocks is left to TestMacOSMountsImages.
func TestLibarchiveReads(t *testing.T) {
	tar, err := exec.LookPath("bsdtar")
	if err != nil {
		tar, err = exec.LookPath("tar")
	}
	if err != nil {
		t.Skip("no tar")
	}
	if v, _ := exec.Command(tar, "--version").Output(); !strings.Contains(string(v), "libarchive") {
		t.Skipf("%s is not libarchive's bsdtar", tar)
	}
	files := map[string]File{
		"VIDEO_TS/VIDEO_TS.IFO": {Data: []byte("DVDVIDEO-VMG")},
		"VIDEO_TS/VTS_01_1.VOB": {Data: bytes.Repeat([]byte{0, 0, 1, 0xBA}, 3*1024+9)},
	}
	for _, tc := range []struct {
		name string
		opt  Options
	}{
		{"primary-multi-extent", Options{MaxExtent: 4 * sector}},
		{"joliet-multi-extent", Options{Joliet: true, MaxExtent: 4 * sector}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img, err := Build(files, tc.opt)
			if err != nil {
				t.Fatal(err)
			}
			iso := filepath.Join(t.TempDir(), "test.iso")
			if err := os.WriteFile(iso, img, 0o644); err != nil {
				t.Fatal(err)
			}
			for name, f := range files {
				got, err := exec.Command(tar, "-xOf", iso, name).Output()
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if !bytes.Equal(got, f.Data) {
					t.Errorf("%s: got %d bytes, want %d", name, len(got), len(f.Data))
				}
			}
		})
	}
}
