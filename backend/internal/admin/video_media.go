package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

const (
	maxCatalogVideoSize = 50 << 20
	maxCatalogCoverSize = 1536 << 10
)

type videoMedia struct {
	body                    io.Reader
	key, kind, mime, digest string
	size, duration          int64
	width, height           int
}

// Walk only the ISO BMFF boxes we need. Never allocate or seek outside the
// enclosing box based on a declared length, and skip the media payload itself.
type movieBox struct {
	kind string
	*io.SectionReader
}

func movieBoxes(box *io.SectionReader, kind string) []movieBox {
	var found []movieBox
	var header [16]byte
	for pos, n := int64(0), 0; pos < box.Size(); n++ {
		if n >= 4096 {
			return nil
		}
		if _, err := box.ReadAt(header[:8], pos); err != nil {
			return nil
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		head := int64(8)
		switch length {
		case 0:
			length = box.Size() - pos
		case 1:
			if _, err := box.ReadAt(header[8:], pos+8); err != nil {
				return nil
			}
			length = int64(binary.BigEndian.Uint64(header[8:]))
			head = 16
		}
		if length < head || length > box.Size()-pos {
			return nil
		}
		name := string(header[4:8])
		if name == kind || kind == "" {
			found = append(found, movieBox{name, io.NewSectionReader(box, pos+head, length-head)})
		}
		pos += length
	}
	return found
}

func movieSection(box *io.SectionReader, path ...string) *io.SectionReader {
	for _, name := range path {
		boxes := movieBoxes(box, name)
		if len(boxes) == 0 {
			return nil
		}
		box = boxes[0].SectionReader
	}
	return box
}

func movieField(box *io.SectionReader, n int, path ...string) []byte {
	box = movieSection(box, path...)
	if box == nil || box.Size() < int64(n) {
		return nil
	}
	b := make([]byte, n)
	if _, err := box.ReadAt(b, 0); err != nil {
		return nil
	}
	return b
}

// The sample description must contain a complete AVC visual sample entry
// with a decoder configuration, not just an "avc1" string in the header.
func hasAVCSample(track *io.SectionReader) bool {
	stsd := movieSection(track, "mdia", "minf", "stbl", "stsd")
	if stsd == nil || stsd.Size() < 8 {
		return false
	}
	header := movieField(stsd, 8)
	if len(header) < 8 {
		return false
	}
	count := binary.BigEndian.Uint32(header[4:])
	entries := movieBoxes(io.NewSectionReader(stsd, 8, stsd.Size()-8), "")
	if count == 0 || int(count) != len(entries) {
		return false
	}
	entry := entries[0]
	if (entry.kind != "avc1" && entry.kind != "avc3") || entry.Size() < 78 {
		return false
	}
	config := movieField(io.NewSectionReader(entry, 78, entry.Size()-78), 7, "avcC")
	return len(config) == 7 && config[0] == 1
}

func inspectMovie(src io.ReaderAt, size int64) (width, height int, duration int64) {
	var sniff [512]byte
	n, _ := src.ReadAt(sniff[:], 0)
	if http.DetectContentType(sniff[:n]) != "video/mp4" {
		return
	}
	var movie *io.SectionReader
	var data bool
	for _, b := range movieBoxes(io.NewSectionReader(src, 0, size), "") {
		if b.kind == "moov" {
			movie = b.SectionReader
		}
		if b.kind == "mdat" && b.Size() > 0 {
			data = true
		}
	}
	if movie == nil || !data {
		return
	}
	header := movieField(movie, 32, "mvhd")
	if len(header) == 0 || header[0] > 1 {
		return
	}
	word := binary.BigEndian.Uint32
	scale, ticks := uint64(word(header[12:])), uint64(word(header[16:]))
	if header[0] == 1 {
		scale, ticks = uint64(word(header[20:])), binary.BigEndian.Uint64(header[24:])
	}
	if scale == 0 || ticks == 0 || ticks > scale*86400 {
		return
	}
	for _, track := range movieBoxes(movie, "trak") {
		box := track.SectionReader
		handler := movieField(box, 12, "mdia", "hdlr")
		if len(handler) == 0 || string(handler[8:12]) != "vide" {
			continue
		}
		if !hasAVCSample(box) {
			continue
		}
		tkhd := movieField(box, 84, "tkhd")
		if len(tkhd) == 0 || tkhd[0] > 1 {
			continue
		}
		if tkhd[0] == 1 {
			tkhd = movieField(box, 96, "tkhd")
			if len(tkhd) == 0 {
				continue
			}
			tkhd = tkhd[12:]
		}
		w, h := int(word(tkhd[76:])>>16), int(word(tkhd[80:])>>16)
		// Phone cameras often encode portrait clips with a quarter-turn matrix.
		if word(tkhd[40:]) == 0 && word(tkhd[56:]) == 0 && word(tkhd[44:]) != 0 {
			w, h = h, w
		}
		if w > 0 && h > 0 && w <= 16384 && h <= 16384 {
			return w, h, int64(ticks * 1000 / scale)
		}
	}
	return
}

func readCatalogMovie(files []*multipart.FileHeader) (*videoMedia, io.Closer, error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	if len(files) != 1 || files[0].Size < 1 || files[0].Size > maxCatalogVideoSize || !strings.EqualFold(filepath.Ext(files[0].Filename), ".mp4") {
		return nil, nil, errors.New("请选择一个不超过 50 MiB 的 MP4 视频")
	}
	f, err := files[0].Open()
	if err != nil {
		return nil, nil, errors.New("视频读取失败")
	}
	w, h, d := inspectMovie(f, files[0].Size)
	if w == 0 || h == 0 || d < 1 {
		f.Close()
		return nil, nil, errors.New("视频无法识别，请使用可播放的 H.264 编码 MP4 文件")
	}
	return &videoMedia{body: f, size: files[0].Size, width: w, height: h, duration: d, kind: "video", mime: "video/mp4"}, f, nil
}

func readCatalogCover(files []*multipart.FileHeader) (*videoMedia, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) != 1 || files[0].Size < 1 || files[0].Size > maxCatalogCoverSize {
		return nil, errors.New("封面不能超过 1.5 MiB")
	}
	f, err := files[0].Open()
	if err != nil {
		return nil, errors.New("封面读取失败")
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 8000000 {
		return nil, errors.New("请选择有效的 JPG 或 PNG 封面")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, errors.New("封面读取失败")
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, errors.New("封面解码失败")
	}
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}); err != nil {
		return nil, errors.New("封面处理失败")
	}
	return &videoMedia{body: &buf, size: int64(buf.Len()), width: cfg.Width, height: cfg.Height, kind: "image", mime: "image/jpeg"}, nil
}

func (m *videoMedia) upload(ctx context.Context, store *storage.Service) error {
	key, err := idgen.New()
	if err != nil {
		return err
	}
	ext := ".mp4"
	if m.kind == "image" {
		ext = ".jpg"
	}
	m.key = "videos/" + key + ext
	sum := sha256.New()
	if err = store.PutObject(ctx, storage.PublicBucket, m.key, io.TeeReader(m.body, sum), m.size, m.mime); err != nil {
		return err
	}
	m.digest = fmt.Sprintf("%x", sum.Sum(nil))
	return nil
}

func (m *videoMedia) insert(ctx context.Context, tx *sql.Tx) (int64, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO media_assets(bucket,object_key,media_type,mime_type,size_bytes,width,height,duration_ms,sha256)
        VALUES(?,?,?,?,?,?,?,?,?)`, storage.PublicBucket, m.key, m.kind, m.mime, m.size, m.width, m.height, m.duration, m.digest)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
