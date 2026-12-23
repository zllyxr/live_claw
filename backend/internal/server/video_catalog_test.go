package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/migrations"
)

type catalogPage struct {
	Items      []catalogCard   `json:"items"`
	Categories []videoCategory `json:"categories"`
	Cursor     string          `json:"next_cursor"`
}

func readCatalogPage(t *testing.T, s *Server, params url.Values, code int) catalogPage {
	t.Helper()
	params.Set("service", "Video.getCatalog")
	r := httptest.NewRequest("POST", "/appapi/", strings.NewReader(params.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.compat(w, r)
	var body struct {
		Data struct {
			Code int
			Info []catalogPage
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Data.Code != code || code == 0 && len(body.Data.Info) != 1 {
		t.Fatalf("want code %d got %s", code, w.Body.String())
	}
	if code != 0 {
		return catalogPage{}
	}
	return body.Data.Info[0]
}

func TestVideoCatalogInvalidParameters(t *testing.T) {
	for _, params := range []url.Values{
		{"category_id": {"-1"}}, {"category_id": {"abc"}}, {"cursor": {"0"}}, {"cursor": {"-1:-2"}},
		{"cursor": {"2147483648:1"}}, {"q": {strings.Repeat("海", 81)}},
	} {
		readCatalogPage(t, &Server{}, params, 400)
	}
}

func TestVideoCatalogVisibilityAndPaging(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CLAW_TEST_MYSQL_DSN is not configured")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	api := db
	if dsn = os.Getenv("CLAW_TEST_API_MYSQL_DSN"); dsn != "" {
		api, err = database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer api.Close()
	}
	s := &Server{db: api, logger: slog.Default(), mediaBaseURL: "/claw-public"}
	key, err := idgen.New()
	if err != nil {
		t.Fatal(err)
	}
	write := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	cat := write("INSERT INTO video_categories(name,sort_order) VALUES(?,5)", key)
	defer db.Exec("DELETE FROM video_categories WHERE id=?", cat)
	hidden := write("INSERT INTO video_categories(name,status) VALUES(?,0)", key+"-x")
	defer db.Exec("DELETE FROM video_categories WHERE id=?", hidden)
	prefix := "videos/" + key
	defer db.Exec("DELETE FROM media_assets WHERE object_key LIKE ?", prefix+"%")
	defer db.Exec("DELETE FROM catalog_videos WHERE category_id IN (?,?)", cat, hidden)
	asset := func(suffix, kind, mime string) int64 {
		return write(`INSERT INTO media_assets(bucket,object_key,media_type,mime_type,size_bytes,width,height,duration_ms,sha256)
            VALUES('claw-public',?,?,?,256,360,640,8250,REPEAT('f',64))`, prefix+suffix, kind, mime)
	}
	movie := asset(".mp4", "video", "video/mp4")
	cover := asset(".jpg", "image", "image/jpeg")
	add := func(i int, c int64, status, sort int) string {
		title := fmt.Sprintf("%s %d", key, i)
		id := write(`INSERT INTO catalog_videos(upload_key,category_id,title,video_asset_id,cover_asset_id,sort_order,status)
                 VALUES(?,?,?,?,?,?,?)`, fmt.Sprintf("%s-%d", key, i), c, title, movie, cover, sort, status)
		return fmt.Sprint(id)
	}
	params := url.Values{"q": {key}}
	add(-1, hidden, 1, 2)
	add(-2, cat, 0, 4)
	first := readCatalogPage(t, s, params, 0)
	if first.Items == nil || len(first.Items) != 0 || first.Cursor != "" {
		t.Fatal("draft or hidden clip exposed")
	}
	var visible bool
	for _, c := range first.Categories {
		if c.ID == hidden {
			t.Fatal("hidden category was exposed")
		}
		if c.ID == cat && c.Name == key {
			visible = true
		}
	}
	if !visible {
		t.Fatal("visible category missing")
	}
	var ids []string
	for i := 0; i < catalogPageSize+3; i++ {
		ids = append(ids, add(i, cat, 1, i/5-3))
	}
	params.Set("category_id", fmt.Sprint(cat))
	first = readCatalogPage(t, s, params, 0)
	if len(first.Items) != catalogPageSize || first.Cursor == "" {
		t.Fatalf("missing first page: %v", first)
	}
	add(30, cat, 1, 99)
	params.Set("cursor", first.Cursor)
	second := readCatalogPage(t, s, params, 0)
	if len(second.Items) != 3 || second.Cursor != "" || second.Categories != nil {
		t.Fatalf("invalid final page: %v", second)
	}
	for i, item := range append(first.Items, second.Items...) {
		if fmt.Sprint(item.ID) != ids[len(ids)-1-i] || item.CategoryID != cat || item.URL != "/claw-public/"+prefix+".mp4" || item.Cover != "/claw-public/"+prefix+".jpg" || item.Duration != 8250 || item.Width != 360 || item.Height != 640 {
			t.Fatalf("unexpected card at %d: %+v", i, item)
		}
	}
	params.Del("cursor")
	params.Set("q", key+" 30")
	if page := readCatalogPage(t, s, params, 0); len(page.Items) != 1 {
		t.Fatal("title filter failed")
	}
	write("UPDATE media_assets SET deleted_at=NOW() WHERE id=?", cover)
	if page := readCatalogPage(t, s, params, 0); len(page.Items) != 0 {
		t.Fatal("deleted media exposed")
	}
}
