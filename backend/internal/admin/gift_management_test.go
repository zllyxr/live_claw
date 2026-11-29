package admin

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/config"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/storage"
	"github.com/zllyxr/live_claw/backend/migrations"
	"google.golang.org/protobuf/encoding/protowire"
)

func sampleGiftMovie(t *testing.T) []byte {
	t.Helper()
	var params []byte
	for _, field := range []protowire.Number{1, 2} {
		params = protowire.AppendFixed32(protowire.AppendTag(params, field, protowire.Fixed32Type), math.Float32bits(24))
	}
	for _, field := range []protowire.Number{3, 4} {
		params = protowire.AppendVarint(protowire.AppendTag(params, field, protowire.VarintType), 24)
	}
	movie := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "2.0.0")
	movie = protowire.AppendBytes(protowire.AppendTag(movie, 2, protowire.BytesType), params)
	movie = protowire.AppendBytes(protowire.AppendTag(movie, 4, protowire.BytesType), []byte{10, 1, 'a'})
	var buf bytes.Buffer
	z := zlib.NewWriter(&buf)
	_, _ = z.Write(movie)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGiftFileValidation(t *testing.T) {
	movie := sampleGiftMovie(t)
	if !validGiftSVGA(movie) || validGiftSVGA(movie[:len(movie)-3]) || validGiftSVGA([]byte("not an animation")) {
		t.Fatal("invalid SVGA validation result")
	}
}

func TestAdminGiftCatalogIntegration(t *testing.T) {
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
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/claw-public/live/gifts/") {
			t.Errorf("unexpected object %s", r.URL.Path)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Method == "DELETE" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("ETag", `"d41d8cd98f00b204e9800998ecf8427e"`)
		w.WriteHeader(200)
	}))
	defer s3.Close()
	host := strings.TrimPrefix(s3.URL, "http://")
	store, err := storage.New(config.Config{MinIOEndpoint: host, MinIOPublicEndpoint: host, MinIOAccessKey: "test-access", MinIOSecretKey: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler{db: db, storage: store}
	key := fmt.Sprintf("qa_%d", time.Now().UnixNano())
	name := "礼物验收" + key
	var icon bytes.Buffer
	_ = png.Encode(&icon, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	send := func(id, version, price, status string, files map[string][]byte, code int) map[string]any {
		t.Helper()
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		for k, v := range map[string]string{"gift_key": key, "name": name, "price_coin": price, "sort_order": "5", "status": status, "version": version} {
			_ = form.WriteField(k, v)
		}
		for k, data := range files {
			field, _, _ := strings.Cut(k, ".")
			f, e := form.CreateFormFile(field, k)
			if e != nil {
				t.Fatal(e)
			}
			_, _ = f.Write(data)
		}
		_ = form.Close()
		r := httptest.NewRequest("POST", "/admin/api/live/gifts", &buf)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		h.saveGift(w, r)
		if w.Code != code {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}
	files := map[string][]byte{"effect.svga": sampleGiftMovie(t), "icon.png": icon.Bytes()}
	send("", "", "1", "1", map[string][]byte{"icon.png": []byte("wrong")}, 400)
	id := send("", "", "1", "1", files, 200)["id"].(string)
	defer db.Exec("DELETE FROM live_gifts WHERE id=?", id)
	var iconID, effectID int64
	if err = db.QueryRow("SELECT icon_asset_id,effect_asset_id FROM live_gifts WHERE id=?", id).Scan(&iconID, &effectID); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM media_assets WHERE id IN (?,?)", iconID, effectID)
	defer db.Exec("DELETE FROM audit_logs WHERE resource_type='live_gift' AND resource_id=?", id)
	send("", "", "1", "1", files, 409)
	send(id, "1", "7", "0", nil, 200)
	send(id, "1", "9", "1", nil, 409)
	send(id, "2", "0", "1", nil, 400)
	r := httptest.NewRequest("GET", "/admin/api/live/gifts?q="+key, nil)
	w := httptest.NewRecorder()
	h.listGifts(w, r)
	var list struct {
		Data struct {
			Items []struct {
				Name   string
				Status int
				Price  int    `json:"price_coin"`
				Icon   string `json:"icon_url"`
				Effect string `json:"effect_url"`
			}
		}
	}
	if err = json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Data.Items) != 1 {
		t.Fatal(w.Body.String())
	}
	item := list.Data.Items[0]
	if item.Name != name || item.Price != 7 || item.Status != 0 || !strings.HasSuffix(item.Icon, ".png") || !strings.HasSuffix(item.Effect, ".svga") {
		t.Fatal(item)
	}
}
