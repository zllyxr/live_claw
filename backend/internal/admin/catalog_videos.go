package admin

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

type catalogVideoSettings struct {
	CategoryID int64  `json:"category_id,string"`
	Title      string `json:"title"`
	Sort       int64  `json:"sort_order"`
	Status     int    `json:"status"`
	Version    int64  `json:"version"`
	VideoID    int64  `json:"video_asset_id,string"`
	CoverID    int64  `json:"cover_asset_id,string"`
}

type adminCatalogVideo struct {
	ID int64 `json:"id,string"`
	catalogVideoSettings
	CategoryName   string `json:"category_name"`
	CategoryStatus int    `json:"category_status"`
	VideoURL       string `json:"video_url"`
	CoverURL       string `json:"cover_url"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	Size           int64  `json:"size_bytes"`
	Duration       int64  `json:"duration_ms"`
	Updated        int64  `json:"updated_at"`
}

func (h *Handler) listCatalogVideos(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page, size := pageParams(r)
	params := r.URL.Query()
	where := " WHERE 1=1"
	args := []any{}
	if q := strings.TrimSpace(params.Get("q")); q != "" {
		if utf8.RuneCountInString(q) > 80 {
			videoError(w, r, 400, "搜索内容过长")
			return
		}
		where += " AND INSTR(v.title,?)>0"
		args = append(args, q)
	}
	if raw := params.Get("category_id"); raw != "" {
		id, err := positiveDecimalID(raw)
		if err != nil {
			videoError(w, r, 400, "分类编号无效")
			return
		}
		where += " AND v.category_id=?"
		args = append(args, id)
	}
	if raw := params.Get("status"); raw != "" {
		if raw != "1" && raw != "0" {
			videoError(w, r, 400, "视频状态无效")
			return
		}
		where += " AND v.status=?"
		args = append(args, raw)
	}
	var total int64
	if err := h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM catalog_videos v"+where, args...).Scan(&total); err != nil {
		videoDBError(w, r, err)
		return
	}
	rows, err := h.db.QueryContext(ctx, `SELECT v.id,v.title,v.sort_order,v.status,v.version,v.category_id,v.video_asset_id,v.cover_asset_id,
        c.name,c.status,m.object_key,p.object_key,m.width,m.height,m.size_bytes,m.duration_ms,FLOOR(UNIX_TIMESTAMP(v.updated_at))
        FROM catalog_videos v JOIN video_categories c ON v.category_id=c.id
        JOIN media_assets m ON v.video_asset_id=m.id JOIN media_assets p ON v.cover_asset_id=p.id`+
		where+" ORDER BY v.sort_order DESC,v.id DESC LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	defer rows.Close()
	items := make([]adminCatalogVideo, 0, size)
	for rows.Next() {
		var item adminCatalogVideo
		err = rows.Scan(&item.ID, &item.Title, &item.Sort, &item.Status, &item.Version, &item.CategoryID, &item.VideoID, &item.CoverID,
			&item.CategoryName, &item.CategoryStatus, &item.VideoURL, &item.CoverURL, &item.Width, &item.Height, &item.Size, &item.Duration, &item.Updated)
		if err != nil {
			videoDBError(w, r, err)
			return
		}
		item.VideoURL = h.mediaAssetURL(storage.PublicBucket, item.VideoURL)
		item.CoverURL = h.mediaAssetURL(storage.PublicBucket, item.CoverURL)
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		videoDBError(w, r, err)
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"items": items, "page": page, "page_size": size, "total": total, "has_more": int64(page*size) < total})
}

var catalogUploadKey = regexp.MustCompile("^[a-zA-Z0-9_-]{8,64}$")

func lockCatalogVideo(ctx context.Context, tx *sql.Tx, id int64) (*catalogVideoSettings, error) {
	var old catalogVideoSettings
	err := tx.QueryRowContext(ctx, `SELECT category_id,title,sort_order,status,version,video_asset_id,cover_asset_id
        FROM catalog_videos WHERE id=? FOR UPDATE`, id).Scan(&old.CategoryID, &old.Title, &old.Sort, &old.Status, &old.Version, &old.VideoID, &old.CoverID)
	return &old, err
}

func (h *Handler) saveCatalogVideo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 52<<20)
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		videoError(w, r, 400, "上传表单无效或文件过大，视频上限为 50 MiB")
		return
	}
	defer r.MultipartForm.RemoveAll()
	id := int64(0)
	key := r.PostFormValue("upload_key")
	if r.PathValue("id") != "" {
		var err error
		id, err = positiveDecimalID(r.PathValue("id"))
		if err != nil {
			videoError(w, r, 400, "视频编号无效")
			return
		}
	} else if !catalogUploadKey.MatchString(key) {
		videoError(w, r, 400, "上传编号无效")
		return
	}
	title := strings.TrimSpace(r.PostFormValue("title"))
	category, e1 := positiveDecimalID(r.PostFormValue("category_id"))
	order, e2 := strconv.ParseInt(r.PostFormValue("sort_order"), 10, 32)
	status, e3 := strconv.Atoi(r.PostFormValue("status"))
	if !validCatalogText(title, 80) || e1 != nil || e2 != nil || e3 != nil || (status != 0 && status != 1) {
		videoError(w, r, 400, "请选择分类，填写 1 至 80 个字的标题、整数排序和上架状态")
		return
	}
	movie, file, err := readCatalogMovie(r.MultipartForm.File["video"])
	if err != nil {
		videoError(w, r, 400, err.Error())
		return
	}
	if file != nil {
		defer file.Close()
	}
	cover, err := readCatalogCover(r.MultipartForm.File["cover"])
	if err != nil {
		videoError(w, r, 400, err.Error())
		return
	}
	if id == 0 && movie == nil {
		videoError(w, r, 400, "请上传视频")
		return
	}
	if movie != nil && cover == nil {
		videoError(w, r, 400, "请等待自动生成封面，或选择自定义封面")
		return
	}
	// Large uploads never hold database locks. Remove new objects if validation,
	// optimistic concurrency or the audit transaction subsequently fails.
	var uploaded []string
	defer func() { h.discardMediaUploads(uploaded) }()
	for _, media := range []*videoMedia{movie, cover} {
		if media == nil {
			continue
		}
		if h.storage == nil {
			videoError(w, r, 503, "未配置视频存储")
			return
		}
		err = media.upload(ctx, h.storage)
		if media.key != "" {
			uploaded = append(uploaded, media.key)
		}
		if err != nil {
			slog.Error("upload catalog media", "error", err)
			videoError(w, r, 500, "视频或封面上传失败，请重试")
			return
		}
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	defer tx.Rollback()
	var categoryStatus int
	err = tx.QueryRowContext(ctx, "SELECT status FROM video_categories WHERE id=? FOR SHARE", category).Scan(&categoryStatus)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	var before *catalogVideoSettings
	v := catalogVideoSettings{CategoryID: category, Title: title, Sort: order, Status: status, Version: 1}
	if id != 0 {
		before, err = lockCatalogVideo(ctx, tx, id)
		if err != nil {
			videoDBError(w, r, err)
			return
		}
		if r.PostFormValue("version") != strconv.FormatInt(before.Version, 10) {
			videoError(w, r, 409, "视频已被更新，请刷新后再编辑")
			return
		}
		v.Version, v.VideoID, v.CoverID = before.Version+1, before.VideoID, before.CoverID
	}
	if status == 1 && categoryStatus != 1 && (before == nil || before.CategoryID != category || before.Status != 1) {
		videoError(w, r, 409, "分类已停用，请先启用分类或保存为下架状态")
		return
	}
	if movie != nil {
		v.VideoID, err = movie.insert(ctx, tx)
	}
	if err == nil && cover != nil {
		v.CoverID, err = cover.insert(ctx, tx)
	}
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	if id == 0 {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `INSERT INTO catalog_videos(upload_key,category_id,title,sort_order,status,video_asset_id,cover_asset_id)
            VALUES(?,?,?,?,?,?,?)`, key, category, title, order, status, v.VideoID, v.CoverID)
		if err == nil {
			id, err = result.LastInsertId()
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE catalog_videos SET category_id=?,title=?,sort_order=?,status=?,video_asset_id=?,cover_asset_id=?,version=? WHERE id=?`,
			category, title, order, status, v.VideoID, v.CoverID, v.Version, id)
	}
	if err == nil {
		err = auditAdmin(ctx, tx, r, "videos.save", "catalog_video", id, before, v)
	}
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	h.commitCatalogVideo(w, r, tx, id, before, v, &uploaded)
}

func (h *Handler) deleteCatalogVideo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var input struct {
		Version int64 `json:"version"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	id, err := positiveDecimalID(r.PathValue("id"))
	if err != nil {
		videoError(w, r, 400, "视频编号无效")
		return
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	defer tx.Rollback()
	before, err := lockCatalogVideo(ctx, tx, id)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	if before.Status != 0 || before.Version != input.Version {
		videoError(w, r, 409, "仅可删除已下架的视频，请刷新并确认状态")
		return
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM catalog_videos WHERE id=?", id)
	if err == nil {
		err = auditAdmin(ctx, tx, r, "videos.delete", "catalog_video", id, before, nil)
	}
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	h.commitCatalogVideo(w, r, tx, id, before, catalogVideoSettings{}, nil)
}

func (h *Handler) commitCatalogVideo(w http.ResponseWriter, r *http.Request, tx *sql.Tx, id int64, old *catalogVideoSettings, next catalogVideoSettings, uploaded *[]string) {
	ctx := r.Context()
	var retired []string
	if old != nil {
		for _, assetID := range []int64{old.VideoID, old.CoverID} {
			if assetID == next.VideoID || assetID == next.CoverID {
				continue
			}
			var key string
			err := tx.QueryRowContext(ctx, `SELECT m.object_key FROM media_assets m WHERE m.id=? AND m.bucket='claw-public' AND m.owner_user_id=0
                AND m.object_key LIKE 'videos/%'
                AND NOT EXISTS (SELECT 1 FROM catalog_videos v WHERE v.video_asset_id=m.id)
                AND NOT EXISTS (SELECT 1 FROM catalog_videos v WHERE v.cover_asset_id=m.id)
                FOR UPDATE`, assetID).Scan(&key)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				videoDBError(w, r, err)
				return
			}
			if _, err = tx.ExecContext(ctx, "UPDATE media_assets SET status=0,deleted_at=NOW(3) WHERE id=?", assetID); err != nil {
				videoDBError(w, r, err)
				return
			}
			retired = append(retired, key)
		}
	}
	// Once commit starts an interrupted response may still mean the new files are in use.
	if uploaded != nil {
		*uploaded = nil
	}
	if err := tx.Commit(); err != nil {
		videoError(w, r, 500, "保存结果待确认，请刷新列表")
		return
	}
	if h.storage != nil {
		h.discardMediaUploads(retired)
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"id": apiDecimalID(id), "version": next.Version})
}
