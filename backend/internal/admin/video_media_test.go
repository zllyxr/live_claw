package admin

import (
	"bytes"
	"encoding/binary"
	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"mime/multipart"
	"testing"
)

func catalogTestMovie(version byte, rotate bool) []byte {
	box := func(kind string, children ...[]byte) []byte {
		data := bytes.Join(children, nil)
		header := binary.BigEndian.AppendUint32(nil, uint32(len(data)+8))
		return append(append(header, kind...), data...)
	}
	mvhd := make([]byte, 32)
	mvhd[0] = version
	tkhd := make([]byte, 84+12*int(version))
	tkhd[0] = version
	put := binary.BigEndian.PutUint32
	if version == 1 {
		put(mvhd[20:], 90000)
		binary.BigEndian.PutUint64(mvhd[24:], 270000)
	} else {
		put(mvhd[12:], 1000)
		put(mvhd[16:], 3000)
	}
	matrix := tkhd[12*int(version):]
	if rotate {
		put(matrix[44:], 1<<16)
		put(matrix[52:], 0xffff0000)
	} else {
		put(matrix[40:], 1<<16)
		put(matrix[56:], 1<<16)
	}
	put(matrix[76:], 640<<16)
	put(matrix[80:], 360<<16)
	handler := box("hdlr", make([]byte, 8), []byte("vide"))
	avc := box("avc1", make([]byte, 78), box("avcC", []byte{1, 66, 0, 30, 255, 225, 0}))
	stsd := box("stsd", binary.BigEndian.AppendUint32(make([]byte, 4), 1), avc)
	media := box("mdia", handler, box("minf", box("stbl", stsd)))
	movie := box("moov", box("mvhd", mvhd), box("trak", box("tkhd", tkhd), media))
	return bytes.Join([][]byte{box("ftyp", []byte("isom\x00\x00\x02\x00isommp41")), movie, box("mdat", []byte{1, 2, 3})}, nil)
}

func TestInspectMovie(t *testing.T) {
	for _, v := range []byte{0, 1} {
		for _, rotate := range []bool{false, true} {
			data := catalogTestMovie(v, rotate)
			w, h, d := inspectMovie(bytes.NewReader(data), int64(len(data)))
			if rotate {
				w, h = h, w
			}
			if w != 640 || h != 360 || d != 3000 {
				t.Fatalf("version=%d rotate=%t got %dx%d %dms", v, rotate, w, h, d)
			}
		}
	}
	data := catalogTestMovie(0, false)
	invalid := func(label string, clip []byte) {
		t.Helper()
		if w, _, _ := inspectMovie(bytes.NewReader(clip), int64(len(clip))); w != 0 {
			t.Fatalf("%s was accepted", label)
		}
	}
	for i := 0; i < len(data); i++ {
		invalid("truncation", data[:i])
	}
	for k, v := range map[string]string{"avc1": "hvc1", "vide": "soun", "mdat": "free", "avcC": "free", "mp41": "isom", "moov": "free"} {
		invalid(k, bytes.Replace(data, []byte(k), []byte(v), 1))
	}
	pos := bytes.Index(data, []byte("moov")) - 4
	for _, size := range []uint32{1, 2, 7, 0xffffffff} {
		bad := bytes.Clone(data)
		binary.BigEndian.PutUint32(bad[pos:], size)
		invalid("invalid size", bad)
	}
	for _, size := range []int64{0, maxCatalogVideoSize + 1} {
		if _, _, err := readCatalogMovie([]*multipart.FileHeader{{Filename: "video.mp4", Size: size}}); err == nil {
			t.Fatal("bad file size accepted")
		}
	}
}

func TestCatalogVideoPermissions(t *testing.T) {
	for _, tc := range []struct {
		permission           string
		read, edit, category bool
	}{
		{"live.rooms.write", false, false, false}, {"videos.read", true, false, false},
		{"videos.write", true, true, false}, {"videos.categories.write", true, false, true},
	} {
		u := adminauth.Admin{Permissions: []string{tc.permission}}
		if hasPermission(u, "videos.read") != tc.read || hasPermission(u, "videos.write") != tc.edit || hasPermission(u, "videos.categories.write") != tc.category {
			t.Errorf("unexpected access for %s", tc.permission)
		}
	}
}
