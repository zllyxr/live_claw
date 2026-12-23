package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/config"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/storage"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestCatalogVideoLifecycle(t *testing.T) {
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
	runtime := db
	if dsn = os.Getenv("CLAW_TEST_ADMIN_MYSQL_DSN"); dsn != "" {
		runtime, err = database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer runtime.Close()
	}
	var objects atomic.Int32
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/claw-public/videos/") {
			t.Errorf("unexpected object %s", r.URL.Path)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.Method {
		case "DELETE":
			objects.Add(-1)
			w.WriteHeader(204)
		case "PUT":
			objects.Add(1)
			w.Header().Set("ETag", `"d41d8cd98f00b204e9800998ecf8427e"`)
			w.WriteHeader(200)
		default:
			t.Errorf("unexpected storage method %s", r.Method)
		}
	}))
	defer s3.Close()
	host := strings.TrimPrefix(s3.URL, "http://")
	store, err := storage.New(config.Config{MinIOEndpoint: host, MinIOPublicEndpoint: host, MinIOAccessKey: "test-access", MinIOSecretKey: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler{db: runtime, storage: store}
	key, err := idgen.New()
	if err != nil {
		t.Fatal(err)
	}
	var cover bytes.Buffer
	if err = png.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 4, 6))); err != nil {
		t.Fatal(err)
	}
	call := func(fn http.HandlerFunc, id string, body io.Reader, mime string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/admin/api/videos", body)
		r.SetPathValue("id", id)
		r.Header.Set("Content-Type", mime)
		w := httptest.NewRecorder()
		fn(w, r)
		if w.Code != status {
			t.Fatalf("expected %d got %d %s", status, w.Code, w.Body.String())
		}
		if status != 200 {
			return ""
		}
		var out struct{ Data struct{ ID string } }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.ID == "" {
			t.Fatalf("bad response %s", w.Body.String())
		}
		return out.Data.ID
	}
	category := func(id, name string, version, status, want int) string {
		t.Helper()
		b, _ := json.Marshal(videoCategoryInput{Name: name, Version: int64(version), Status: status})
		return call(h.saveVideoCategory, id, bytes.NewReader(b), "application/json", want)
	}
	remove := func(fn http.HandlerFunc, id string, version, want int) {
		t.Helper()
		call(fn, id, strings.NewReader(fmt.Sprintf(`{"version":%d}`, version)), "application/json", want)
	}
	category("", "全部", 0, 1, 400)
	cat := category("", key, 0, 1, 200)
	defer db.Exec("DELETE FROM video_categories WHERE id=?", cat)
	defer db.Exec("DELETE FROM audit_logs WHERE resource_type='video_category' AND resource_id=?", cat)
	category("", key, 0, 1, 409)
	category(cat, key, 0, 0, 409)
	save := func(id, version, status string, withFiles bool, want int) string {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		for k, v := range map[string]string{"version": version, "upload_key": key, "category_id": cat, "title": key, "sort_order": "2", "status": status} {
			if err := form.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if withFiles {
			for field, data := range map[string][]byte{"video.mp4": catalogTestMovie(1, true), "cover.png": cover.Bytes()} {
				name, _, _ := strings.Cut(field, ".")
				file, err := form.CreateFormFile(name, field)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = file.Write(data); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		return call(h.saveCatalogVideo, id, &buf, form.FormDataContentType(), want)
	}
	save("", "", "1", false, 400)
	id := save("", "", "1", true, 200)
	defer db.Exec("DELETE FROM audit_logs WHERE resource_type='catalog_video' AND resource_id=?", id)
	var movie, picture int64
	if err = db.QueryRow("SELECT video_asset_id,cover_asset_id FROM catalog_videos WHERE id=?", id).Scan(&movie, &picture); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM media_assets WHERE id IN (?,?)", movie, picture)
	defer db.Exec("DELETE FROM catalog_videos WHERE id=?", id)
	save("", "", "1", true, 409)
	save(id, "0", "0", true, 409)
	if n := objects.Load(); n != 2 {
		t.Fatalf("unexpected storage count after conflicts %d", n)
	}
	remove(h.deleteVideoCategory, cat, 1, 409)
	remove(h.deleteCatalogVideo, id, 1, 409)
	save(id, "1", "0", false, 200)
	category(cat, key, 1, 0, 200)
	save(id, "2", "1", false, 409)
	remove(h.deleteVideoCategory, cat, 2, 409)
	remove(h.deleteCatalogVideo, id, 2, 200)
	remove(h.deleteVideoCategory, cat, 2, 200)
	if n := objects.Load(); n != 0 {
		t.Fatalf("objects leaked after deletion: %d", n)
	}
	var retired int
	if err = db.QueryRow("SELECT COUNT(*) FROM media_assets WHERE id IN (?,?) AND status=0 AND deleted_at IS NOT NULL", movie, picture).Scan(&retired); err != nil || retired != 2 {
		t.Fatalf("retired assets: %d, error %v", retired, err)
	}
}
