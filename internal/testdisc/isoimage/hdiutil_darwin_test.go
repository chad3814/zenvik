//go:build integration && darwin

package isoimage

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestMacOSMountsImages checks the writer against the macOS ISO 9660
// driver (cd9660). Multi-extent layouts are left to TestLibarchiveReads:
// cd9660 shows only a multi-extent file's last extent.
func TestMacOSMountsImages(t *testing.T) {
	files := map[string]File{
		"VIDEO_TS/VIDEO_TS.IFO": {Data: []byte("DVDVIDEO-VMG")},
		"VIDEO_TS/VTS_01_1.VOB": {Data: bytes.Repeat([]byte{0, 0, 1, 0xBA}, 3*1024+9)},
		"AUDIO_TS/EMPTY.BIN":    {},
	}
	for _, tc := range []struct {
		name string
		opt  Options
	}{
		{"primary", Options{Label: "ZENVIK_ISO"}},
		{"joliet", Options{Label: "Zenvik ISO", Joliet: true}},
		{"xar", Options{Label: "ZENVIK_XAR", Joliet: true, XARBlocks: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img, err := Build(files, tc.opt)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			iso := filepath.Join(dir, "test.iso")
			if err := os.WriteFile(iso, img, 0o644); err != nil {
				t.Fatal(err)
			}
			mnt := filepath.Join(dir, "mnt")
			if err := os.Mkdir(mnt, 0o755); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("hdiutil", "attach", "-readonly", "-nobrowse",
				"-imagekey", "diskimage-class=CRawDiskImage", "-mountpoint", mnt, iso).CombinedOutput()
			if err != nil {
				t.Fatalf("hdiutil attach: %v\n%s", err, out)
			}
			t.Cleanup(func() { _ = exec.Command("hdiutil", "detach", "-force", mnt).Run() })
			for name, f := range files {
				got, err := os.ReadFile(filepath.Join(mnt, filepath.FromSlash(name)))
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
