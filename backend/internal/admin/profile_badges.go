package admin

import (
	"bytes"
	"database/sql"
	"errors"
	"image/png"
	"net/http"
	"strconv"

	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

type profileBadge struct {
	Slot    int    `json:"slot"`
	Version int    `json:"version"`
	URL     string `json:"url"`
}

func (h *Handler) listProfileBadges(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.QueryContext(r.Context(), "SELECT slot,version,object_key FROM profile_badge_icons ORDER BY slot")
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "读取徽章失败")
		return
	}
	defer rows.Close()
	items := make([]profileBadge, 0, 19)
	for rows.Next() {
		var b profileBadge
		var key string
		if err = rows.Scan(&b.Slot, &b.Version, &key); err != nil {
			break
		}
		b.URL = h.mediaAssetURL(storage.PublicBucket, key)
		items = append(items, b)
	}
	if err != nil || rows.Err() != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "读取徽章失败")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{"items": items})
}

func badgePNG(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > 2<<20 {
		return nil, errors.New("请选择不超过 2 MB 的透明 PNG")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 1024 || cfg.Height > 1024 {
		return nil, errors.New("PNG 宽高不能超过 1024 像素")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("无法读取 PNG 图标")
	}
	var clear, visible bool
	for y := 0; y < cfg.Height && !(clear && visible); y++ {
		for x := 0; x < cfg.Width; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			clear = clear || a == 0
			visible = visible || a > 0
			if clear && visible {
				break
			}
		}
	}
	if !clear || !visible {
		return nil, errors.New("徽章须包含可见图案和透明背景")
	}
	var out bytes.Buffer
	if err = png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (h *Handler) saveProfileBadge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code int, msg string) { httpx.Error(w, httpx.RequestID(ctx), code, code, msg) }
	slot, err := strconv.Atoi(r.PathValue("slot"))
	if err != nil || slot < 1 || slot > 19 {
		fail(400, "徽章无效")
		return
	}
	var req struct {
		Version *int   `json:"version"`
		Data    []byte `json:"data"`
		Reset   bool   `json:"reset"`
	}
	if !decodeLimitedJSON(w, r, &req, 3<<20) {
		return
	}
	if req.Version == nil || *req.Version < 0 || req.Reset && len(req.Data) > 0 {
		fail(400, "徽章参数无效")
		return
	}
	var data []byte
	if !req.Reset {
		data, err = badgePNG(req.Data)
		if err != nil {
			fail(400, err.Error())
			return
		}
		if h.storage == nil {
			fail(503, "图片存储尚未配置")
			return
		}
	}
	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		fail(500, "保存徽章失败")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	var previous string
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT object_key,version FROM profile_badge_icons WHERE slot=? FOR UPDATE", slot).Scan(&previous, &version); err != nil {
		fail(500, "读取徽章失败")
		return
	}
	if version != *req.Version {
		fail(409, "徽章已更新，请刷新后重试")
		return
	}
	key := ""
	var uploaded []string
	defer func() { h.discardProfileUploads(uploaded) }()
	if !req.Reset {
		id, err := idgen.New()
		if err != nil {
			fail(500, "保存徽章失败")
			return
		}
		key = "profile-badges/" + strconv.Itoa(slot) + "/" + id + ".png"
		uploaded = []string{key}
		if err = h.storage.PutObject(ctx, storage.PublicBucket, key, bytes.NewReader(data), int64(len(data)), "image/png"); err != nil {
			fail(500, "上传徽章失败")
			return
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE profile_badge_icons SET object_key=?,version=version+1 WHERE slot=?", key, slot); err != nil {
		fail(500, "更新徽章失败")
		return
	}
	if err = auditAdmin(ctx, tx, r, "profile_badge.update", "profile_badge", slot, previous, key); err != nil {
		fail(500, "记录徽章审计失败")
		return
	}
	uploaded = nil // A lost commit receipt can still mean the icon is in use.
	if err = tx.Commit(); err != nil {
		fail(500, "提交徽章失败")
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), profileBadge{Slot: slot, Version: version + 1, URL: h.mediaAssetURL(storage.PublicBucket, key)})
}
