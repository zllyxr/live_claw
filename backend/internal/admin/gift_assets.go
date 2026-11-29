package admin

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"path/filepath"
	"strings"

	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/storage"
	"google.golang.org/protobuf/encoding/protowire"
)

type giftAsset struct {
	data                  []byte
	extension, kind, mime string
	width, height         int
}

func readGiftAsset(files []*multipart.FileHeader, extension string) (*giftAsset, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) != 1 || !strings.EqualFold(filepath.Ext(files[0].Filename), "."+extension) {
		return nil, fmt.Errorf("请选择 %s 文件", extension)
	}
	limit := int64(16 << 20)
	if extension == "png" {
		limit = 8 << 20
	}
	if files[0].Size < 1 || files[0].Size > limit {
		return nil, fmt.Errorf("%s 文件大小须在 %d MiB 以内", extension, limit>>20)
	}
	f, err := files[0].Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != files[0].Size {
		return nil, errors.New("素材读取失败")
	}
	a := &giftAsset{data: data, extension: extension, kind: "animation", mime: "application/octet-stream"}
	if extension == "svga" {
		if !validGiftSVGA(data) {
			return nil, errors.New("请选择有效的 SVGA 2.x 动画")
		}
		return a, nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, errors.New("请选择有效的 PNG 图标，长宽最多 4096 像素")
	}
	if _, err = png.Decode(bytes.NewReader(data)); err != nil {
		return nil, errors.New("PNG 图标无法解码")
	}
	a.kind, a.mime, a.width, a.height = "image", "image/png", cfg.Width, cfg.Height
	return a, nil
}

// SVGA 2.x is a zlib-compressed protobuf MovieEntity. Read its version,
// MovieParams and sprite track before publishing an uploaded effect.
func validGiftSVGA(data []byte) bool {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return false
	}
	defer reader.Close()
	const limit = 32 << 20
	movie, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(movie) > limit {
		return false
	}
	var version, params, track bool
	for len(movie) > 0 {
		n, t, k := protowire.ConsumeTag(movie)
		if k < 0 {
			return false
		}
		movie = movie[k:]
		size := protowire.ConsumeFieldValue(n, t, movie)
		if size < 0 {
			return false
		}
		if t == protowire.BytesType {
			value, _ := protowire.ConsumeBytes(movie)
			switch n {
			case 1:
				version = strings.HasPrefix(string(value), "2.")
			case 2:
				params = validGiftMovieParams(value)
			case 4:
				track = track || len(value) > 0
			}
		}
		movie = movie[size:]
	}
	return version && params && track
}

func validGiftMovieParams(data []byte) bool {
	var width, height float32
	var fps, frames uint64
	for len(data) > 0 {
		n, t, k := protowire.ConsumeTag(data)
		if k < 0 {
			return false
		}
		data = data[k:]
		size := protowire.ConsumeFieldValue(n, t, data)
		if size < 0 {
			return false
		}
		if t == protowire.Fixed32Type {
			v, _ := protowire.ConsumeFixed32(data)
			switch n {
			case 1:
				width = math.Float32frombits(v)
			case 2:
				height = math.Float32frombits(v)
			}
		}
		if t == protowire.VarintType {
			v, _ := protowire.ConsumeVarint(data)
			switch n {
			case 3:
				fps = v
			case 4:
				frames = v
			}
		}
		data = data[size:]
	}
	return width > 0 && width <= 8192 && height > 0 && height <= 8192 && fps > 0 && fps <= 120 && frames > 0 && frames <= fps*120
}

func (h *Handler) storeGiftAsset(ctx context.Context, tx *sql.Tx, a *giftAsset, keys *[]string) (int64, error) {
	id, err := idgen.New()
	if err != nil {
		return 0, err
	}
	key := "live/gifts/" + id + "." + a.extension
	*keys = append(*keys, key)
	if err = h.storage.PutObject(ctx, storage.PublicBucket, key, bytes.NewReader(a.data), int64(len(a.data)), a.mime); err != nil {
		return 0, err
	}
	row, err := tx.ExecContext(ctx, `INSERT INTO media_assets(bucket,object_key,media_type,mime_type,size_bytes,width,height,sha256,status)
        VALUES(?,?,?,?,?,?,?,?,1)`, storage.PublicBucket, key, a.kind, a.mime, len(a.data), a.width, a.height, fmt.Sprintf("%x", sha256.Sum256(a.data)))
	if err != nil {
		return 0, err
	}
	return row.LastInsertId()
}
