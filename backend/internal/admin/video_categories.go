package admin

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
)

type videoCategoryInput struct {
	Name    string `json:"name"`
	Sort    int32  `json:"sort_order"`
	Status  int    `json:"status"`
	Version int64  `json:"version"`
}

type adminVideoCategory struct {
	ID int64 `json:"id,string"`
	videoCategoryInput
	VideoCount int64 `json:"video_count"`
}

func videoError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	httpx.Error(w, httpx.RequestID(r.Context()), code, code, msg)
}

func videoDBError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		videoError(w, r, 404, "视频或分类已不存在，请刷新列表")
		return
	}
	var dbErr *mysql.MySQLError
	if errors.As(err, &dbErr) {
		switch dbErr.Number {
		case 1062:
			videoError(w, r, 409, "分类名称已存在或视频已上传，请刷新列表")
			return
		// Restricted database users may receive the less detailed 1217/1216
		// variants of the same foreign-key errors.
		case 1217, 1451:
			videoError(w, r, 409, "分类中仍有视频，请先移出视频")
			return
		case 1216, 1452:
			videoError(w, r, 409, "所选分类已失效，请刷新列表")
			return
		}
	}
	slog.Error("video catalog", "request_id", httpx.RequestID(r.Context()), "error", err)
	videoError(w, r, 500, "视频库操作失败，请刷新列表后重试")
}

func validCatalogText(v string, limit int) bool {
	return v != "" && utf8.ValidString(v) && utf8.RuneCountInString(v) <= limit && !strings.ContainsAny(v, "\r\n\x00")
}

func (h *Handler) listVideoCategories(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := h.db.QueryContext(ctx, `SELECT c.id,c.name,c.sort_order,c.status,c.version,
        (SELECT COUNT(*) FROM catalog_videos v WHERE v.category_id=c.id)
        FROM video_categories c ORDER BY c.sort_order DESC,c.id`)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	defer rows.Close()
	items := []adminVideoCategory{}
	for rows.Next() {
		var c adminVideoCategory
		if err = rows.Scan(&c.ID, &c.Name, &c.Sort, &c.Status, &c.Version, &c.VideoCount); err != nil {
			videoDBError(w, r, err)
			return
		}
		items = append(items, c)
	}
	if err = rows.Err(); err != nil {
		videoDBError(w, r, err)
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"items": items})
}

func (h *Handler) saveVideoCategory(w http.ResponseWriter, r *http.Request) {
	h.mutateVideoCategory(w, r, false)
}

func (h *Handler) deleteVideoCategory(w http.ResponseWriter, r *http.Request) {
	h.mutateVideoCategory(w, r, true)
}

func (h *Handler) mutateVideoCategory(w http.ResponseWriter, r *http.Request, remove bool) {
	ctx := r.Context()
	var input videoCategoryInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !remove && (!validCatalogText(input.Name, 30) || input.Status < 0 || input.Status > 1) {
		videoError(w, r, 400, "请填写 1 至 30 个字的分类名称并选择状态")
		return
	}
	if !remove {
		switch strings.ToLower(input.Name) {
		case "全部", "all", "すべて", "전체", "tất cả":
			videoError(w, r, 400, "「全部」为系统分类，请使用其他名称")
			return
		}
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	defer tx.Rollback()
	var id int64
	var before, after *videoCategoryInput
	action := "videos.category.save"
	if r.PathValue("id") == "" && !remove {
		input.Version = 1
		after = &input
		var result sql.Result
		result, err = tx.ExecContext(ctx, "INSERT INTO video_categories(name,sort_order,status) VALUES(?,?,?)", input.Name, input.Sort, input.Status)
		if err == nil {
			id, err = result.LastInsertId()
		}
	} else {
		id, err = positiveDecimalID(r.PathValue("id"))
		if err != nil {
			videoError(w, r, 400, "分类编号无效")
			return
		}
		before = &videoCategoryInput{}
		err = tx.QueryRowContext(ctx, "SELECT name,sort_order,status,version FROM video_categories WHERE id=? FOR UPDATE", id).Scan(&before.Name, &before.Sort, &before.Status, &before.Version)
		if err != nil {
			videoDBError(w, r, err)
			return
		}
		if input.Version != before.Version {
			videoError(w, r, 409, "分类已更新，请刷新后再编辑")
			return
		}
		if remove {
			action = "videos.category.delete"
			// The foreign key also protects videos in concurrent uploads and offline videos.
			_, err = tx.ExecContext(ctx, "DELETE FROM video_categories WHERE id=?", id)
		} else {
			input.Version++
			after = &input
			_, err = tx.ExecContext(ctx, "UPDATE video_categories SET name=?,sort_order=?,status=?,version=? WHERE id=?", input.Name, input.Sort, input.Status, input.Version, id)
		}
	}
	if err == nil {
		err = auditAdmin(ctx, tx, r, action, "video_category", id, before, after)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		videoDBError(w, r, err)
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"id": apiDecimalID(id), "version": input.Version})
}
