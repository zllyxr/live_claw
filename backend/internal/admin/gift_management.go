package admin

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

type giftSettings struct {
	Name     string `json:"name"`
	Price    int64  `json:"price_coin"`
	Status   int    `json:"status"`
	Sort     int64  `json:"sort_order"`
	IconID   int64  `json:"icon_id,string"`
	EffectID int64  `json:"effect_id,string"`
	Version  int64  `json:"version"`
}

var giftKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,60}$`)

func (h *Handler) listGifts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page, size := pageParams(r)
	q := "%" + escapeLike(strings.TrimSpace(r.URL.Query().Get("q"))) + "%"
	fail := func() { httpx.Error(w, httpx.RequestID(ctx), 500, 500, "读取礼物失败") }
	var total int64
	if err := h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM live_gifts WHERE name LIKE ?", q).Scan(&total); err != nil {
		fail()
		return
	}
	rows, err := h.db.QueryContext(ctx, `SELECT g.id,g.gift_key,g.name,g.price_coin,g.status,g.sort_order,g.version,
        COALESCE(i.object_key,''),COALESCE(e.object_key,'') FROM live_gifts g
        LEFT JOIN media_assets i ON i.id=g.icon_asset_id AND i.status=1
        LEFT JOIN media_assets e ON e.id=g.effect_asset_id AND e.status=1
        WHERE g.name LIKE ? ORDER BY g.sort_order DESC,g.id LIMIT ? OFFSET ?`, q, size, (page-1)*size)
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0, size)
	for rows.Next() {
		var id, price, sort, version int64
		var key, name, icon, effect string
		var status int
		if err = rows.Scan(&id, &key, &name, &price, &status, &sort, &version, &icon, &effect); err != nil {
			fail()
			return
		}
		items = append(items, map[string]any{"id": strconv.FormatInt(id, 10), "gift_key": key, "name": name, "price_coin": price, "status": status, "sort_order": sort, "version": version,
			"icon_url": h.mediaAssetURL(storage.PublicBucket, icon), "effect_url": h.mediaAssetURL(storage.PublicBucket, effect)})
	}
	if rows.Err() != nil {
		fail()
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"items": items, "page": page, "page_size": size, "total": total, "has_more": int64(page*size) < total})
}

func (h *Handler) saveGift(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	reject := func(code int, msg string) { httpx.Error(w, httpx.RequestID(ctx), code, code, msg) }
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		reject(400, "礼物表单无效或上传超过 25 MiB")
		return
	}
	defer r.MultipartForm.RemoveAll()
	name := strings.TrimSpace(r.PostFormValue("name"))
	price, e1 := strconv.ParseInt(r.PostFormValue("price_coin"), 10, 64)
	sort, e2 := strconv.ParseInt(r.PostFormValue("sort_order"), 10, 32)
	status, e3 := strconv.Atoi(r.PostFormValue("status"))
	if name == "" || utf8.RuneCountInString(name) > 100 || e1 != nil || price < 1 || price > 1000000000 || e2 != nil || e3 != nil || (status != 0 && status != 1) {
		reject(400, "请填写礼物名称、1 至 10 亿的整数星币价格、整数排序和上下架状态")
		return
	}
	icon, err := readGiftAsset(r.MultipartForm.File["icon"], "png")
	if err != nil {
		reject(400, err.Error())
		return
	}
	effect, err := readGiftAsset(r.MultipartForm.File["effect"], "svga")
	if err != nil {
		reject(400, err.Error())
		return
	}
	if (icon != nil || effect != nil) && h.storage == nil {
		reject(503, "素材存储不可用")
		return
	}
	creating := r.PathValue("id") == ""
	var id int64
	key := r.PostFormValue("gift_key")
	if creating {
		if !giftKeyPattern.MatchString(key) || icon == nil {
			reject(400, "新增礼物需要有效编号和 PNG 图标")
			return
		}
	} else {
		id, err = strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 1 {
			reject(400, "礼物编号无效")
			return
		}
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		reject(500, "保存礼物失败")
		return
	}
	defer tx.Rollback()
	var before *giftSettings
	g := giftSettings{Name: name, Price: price, Status: status, Sort: sort, Version: 1}
	if !creating {
		var old giftSettings
		err = tx.QueryRowContext(ctx, `SELECT name,price_coin,status,sort_order,icon_asset_id,effect_asset_id,version FROM live_gifts WHERE id=? FOR UPDATE`, id).Scan(&old.Name, &old.Price, &old.Status, &old.Sort, &old.IconID, &old.EffectID, &old.Version)
		if errors.Is(err, sql.ErrNoRows) {
			reject(404, "礼物不存在")
			return
		}
		if err != nil {
			reject(500, "读取礼物失败")
			return
		}
		if r.PostFormValue("version") != strconv.FormatInt(old.Version, 10) {
			reject(409, "礼物已更新，请刷新后重试")
			return
		}
		before = &old
		g.IconID, g.EffectID, g.Version = old.IconID, old.EffectID, old.Version+1
	}
	var uploaded []string
	defer func() { h.discardProfileUploads(uploaded) }()
	if icon != nil {
		g.IconID, err = h.storeGiftAsset(ctx, tx, icon, &uploaded)
		if err != nil {
			reject(500, "保存图标失败")
			return
		}
	}
	if effect != nil {
		g.EffectID, err = h.storeGiftAsset(ctx, tx, effect, &uploaded)
		if err != nil {
			reject(500, "保存特效失败")
			return
		}
	}
	if creating {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `INSERT INTO live_gifts(gift_key,name,price_coin,status,sort_order,icon_asset_id,effect_asset_id) VALUES(?,?,?,?,?,?,?)`, key, g.Name, g.Price, g.Status, g.Sort, g.IconID, g.EffectID)
		if err == nil {
			id, err = result.LastInsertId()
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE live_gifts SET name=?,price_coin=?,status=?,sort_order=?,icon_asset_id=?,effect_asset_id=?,version=? WHERE id=?`, g.Name, g.Price, g.Status, g.Sort, g.IconID, g.EffectID, g.Version, id)
	}
	var duplicate *mysql.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		reject(409, "该礼物编号已存在，请刷新列表")
		return
	}
	if err == nil {
		err = auditAdmin(ctx, tx, r, "live.gift.save", "live_gift", id, before, g)
	}
	if err != nil {
		reject(500, "保存礼物失败")
		return
	}
	// A commit error can have an unknown outcome. Keep the immutable files once commit starts.
	uploaded = nil
	if err = tx.Commit(); err != nil {
		reject(500, "保存结果待确认，请刷新列表")
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"id": strconv.FormatInt(id, 10), "version": g.Version})
}
