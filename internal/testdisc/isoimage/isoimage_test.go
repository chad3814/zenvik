package isoimage

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func sectorAt(img []byte, n int) []byte { return img[n*sector : (n+1)*sector] }

func TestDescriptors(t *testing.T) {
	img, err := Build(map[string]File{"VIDEO_TS/VIDEO_TS.IFO": {Data: []byte("DVDVIDEO-VMG")}},
		Options{Label: "My Disc", Joliet: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(img)%sector != 0 {
		t.Fatalf("image is %d bytes, not whole sectors", len(img))
	}
	for i, want := range []byte{1, 2, 255} {
		d := sectorAt(img, 16+i)
		if d[0] != want || string(d[1:6]) != "CD001" || d[6] != 1 {
			t.Errorf("sector %d: type %d id %q version %d, want type %d", 16+i, d[0], d[1:6], d[6], want)
		}
	}
	pvd, svd := sectorAt(img, 16), sectorAt(img, 17)
	if got := string(bytes.TrimRight(pvd[40:72], " ")); got != "MY DISC" {
		t.Errorf("primary volume id %q", got)
	}
	if got := ucs2("My Disc"); !bytes.Equal(svd[40:40+len(got)], got) {
		t.Errorf("Joliet volume id % x", svd[40:56])
	}
	if string(svd[88:91]) != "%/E" {
		t.Errorf("Joliet escape %q", svd[88:91])
	}
	if n := binary.LittleEndian.Uint32(pvd[80:]); int(n)*sector != len(img) {
		t.Errorf("volume space %d sectors, image is %d", n, len(img)/sector)
	}
	if binary.BigEndian.Uint32(pvd[84:]) != binary.LittleEndian.Uint32(pvd[80:]) {
		t.Error("both-endian volume space size halves differ")
	}
}

func TestRecordsDontCrossSectors(t *testing.T) {
	files := map[string]File{}
	for i := range 200 {
		files[string(rune('a'+i%26))+string(rune('a'+i/26))+"_long_file_name.dat"] = File{Data: []byte{byte(i)}}
	}
	img, err := Build(files, Options{Joliet: true})
	if err != nil {
		t.Fatal(err)
	}
	root := sectorAt(img, 16)[156:]
	loc := int(binary.LittleEndian.Uint32(root[2:]))
	size := int(binary.LittleEndian.Uint32(root[10:]))
	if size <= sector {
		t.Fatalf("root directory is %d bytes; want more than a sector for this test", size)
	}
	dir := img[loc*sector : loc*sector+size]
	count := 0
	for off := 0; off < len(dir); {
		n := int(dir[off])
		if n == 0 {
			off = (off/sector + 1) * sector
			continue
		}
		if off/sector != (off+n-1)/sector {
			t.Fatalf("record at %d (%d bytes) crosses a sector", off, n)
		}
		count++
		off += n
	}
	if count != 202 {
		t.Errorf("%d records, want 202", count)
	}
}

func TestMultiExtentSplit(t *testing.T) {
	if got := split(5*sector+7, 2*sector+100); len(got) != 3 || got[0] != 2*sector || got[2] != sector+7 {
		t.Errorf("split = %v", got)
	}
	if got := split(0, sector); len(got) != 1 || got[0] != 0 {
		t.Errorf("split of empty file = %v", got)
	}
}

func TestPrimaryIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		n    node
		want string
	}{
		{node{name: "video_ts.ifo"}, "VIDEO_TS.IFO;1"},
		{node{name: "README"}, "README.;1"},
		{node{name: "Video_TS", dir: true}, "VIDEO_TS"},
	} {
		if got := string(ident(&tc.n, primary)); got != tc.want {
			t.Errorf("ident(%q) = %q, want %q", tc.n.name, got, tc.want)
		}
	}
}
