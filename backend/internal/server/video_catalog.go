package server

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const catalogPageSize = 16

type videoCategory struct {
	ID   int64  `json:"id,string"`
	Name string `json:"name"`
}

type catalogCard struct {
	ID         int64  `json:"id,string"`
	CategoryID int64  `json:"category_id,string"`
	Title      string `json:"title"`
	URL        string `json:"video_url"`
	Cover      string `json:"cover_url"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Duration   int64  `json:"duration_ms"`
	order      int64
}

// The editorial feed has its own namespace. It must never fall back to user posts.
func (s *Server) compatVideoCatalog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	category := strings.TrimSpace(r.FormValue("category_id"))
	var categoryID int64
	var err error
	if category != "" {
		categoryID, err = strconv.ParseInt(category, 10, 64)
		if err != nil || categoryID < 0 {
			writeCompat(w, 400, "视频分类编号无效", nil)
			return
		}
	}
	query := strings.TrimSpace(r.FormValue("q"))
	if utf8.RuneCountInString(query) > 80 {
		writeCompat(w, 400, "搜索内容过长", nil)
		return
	}
	// Keyset paging avoids duplicating/skipping cards when new videos are published.
	cursor := r.FormValue("cursor")
	var sortOrder, afterID int64
	if cursor != "" {
		order, id, ok := strings.Cut(cursor, ":")
		n, e1 := strconv.ParseInt(order, 10, 32)
		k, e2 := strconv.ParseInt(id, 10, 64)
		if !ok || e1 != nil || e2 != nil || k < 1 {
			writeCompat(w, 400, "视频分页参数无效", nil)
			return
		}
		sortOrder, afterID = n, k
	}
	fail := func(err error) {
		s.logger.Error("load video catalog", "error", err)
		writeCompat(w, 500, "视频列表加载失败", nil)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		fail(err)
		return
	}
	defer tx.Rollback()
	cats := make([]videoCategory, 0)
	if cursor == "" {
		rows, err := tx.QueryContext(ctx, "SELECT id,name FROM video_categories WHERE status=1 ORDER BY sort_order DESC,id")
		if err != nil {
			fail(err)
			return
		}
		for rows.Next() {
			var item videoCategory
			if err = rows.Scan(&item.ID, &item.Name); err != nil {
				rows.Close()
				fail(err)
				return
			}
			cats = append(cats, item)
		}
		if err = rows.Err(); err != nil {
			fail(err)
			return
		}
	}
	statement := `SELECT v.id,v.category_id,v.title,v.sort_order,m.object_key,p.object_key,m.width,m.height,m.duration_ms
        FROM catalog_videos v
        JOIN video_categories c ON c.id=v.category_id AND c.status=1
        JOIN media_assets m ON m.id=v.video_asset_id AND m.status=1 AND m.media_type='video' AND m.bucket='claw-public' AND m.deleted_at IS NULL
        JOIN media_assets p ON p.id=v.cover_asset_id AND p.status=1 AND p.media_type='image' AND p.bucket='claw-public' AND p.deleted_at IS NULL
        WHERE v.status=1`
	args := []any{}
	if categoryID > 0 {
		statement += " AND v.category_id=?"
		args = append(args, categoryID)
	}
	if query != "" {
		statement += " AND INSTR(v.title,?)>0"
		args = append(args, query)
	}
	if cursor != "" {
		statement += " AND (v.sort_order<? OR (v.sort_order=? AND v.id<?))"
		args = append(args, sortOrder, sortOrder, afterID)
	}
	rows, err := tx.QueryContext(ctx, statement+" ORDER BY v.sort_order DESC,v.id DESC LIMIT ?", append(args, catalogPageSize+1)...)
	if err != nil {
		fail(err)
		return
	}
	defer rows.Close()
	items := make([]catalogCard, 0, catalogPageSize+1)
	for rows.Next() {
		var item catalogCard
		if err = rows.Scan(&item.ID, &item.CategoryID, &item.Title, &item.order, &item.URL, &item.Cover, &item.Width, &item.Height, &item.Duration); err != nil {
			fail(err)
			return
		}
		item.URL = s.mediaURL(item.URL)
		item.Cover = s.mediaURL(item.Cover)
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		fail(err)
		return
	}
	if err = tx.Commit(); err != nil {
		fail(err)
		return
	}
	next := ""
	if len(items) > catalogPageSize {
		items = items[:catalogPageSize]
		last := items[len(items)-1]
		next = strconv.FormatInt(last.order, 10) + ":" + strconv.FormatInt(last.ID, 10)
	}
	data := map[string]any{"items": items, "next_cursor": next}
	if cursor == "" {
		data["categories"] = cats
	}
	writeCompat(w, 0, "", data)
}
