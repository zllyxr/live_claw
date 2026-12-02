package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
)

// This fixture is a freshly migrated disposable database with the production admin grants.
func TestLiveBotAdminSettingsAndTemplates(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_BOT_ADMIN_DSN")
	if dsn == "" {
		t.Skip("requires a disposable bot admin fixture")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	authService := adminauth.New(db)
	h := &Handler{db: db, auth: authService, static: http.NotFoundHandler()}
	mux := http.NewServeMux()
	h.Register(mux)
	password := "disposable-bot-fixture-password"
	hash, err := adminauth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) int64 {
		t.Helper()
		result, err := db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	actor := exec("INSERT INTO admin_users(username,password_hash) VALUES('bot-test-admin',?)", hash)
	role := exec("INSERT INTO admin_roles(role_key,name) VALUES('bot_test','Bot test')")
	exec("INSERT INTO admin_user_roles(admin_user_id,role_id) VALUES(?,?)", actor, role)
	grant := func(key string) {
		exec("INSERT INTO admin_role_permissions(role_id,permission_id) SELECT ?,id FROM admin_permissions WHERE permission_key=?", role, key)
	}
	revoke := func(key string) {
		exec("DELETE FROM admin_role_permissions WHERE role_id=? AND permission_id=(SELECT id FROM admin_permissions WHERE permission_key=?)", role, key)
	}
	grant("live.rooms.read")
	grant("live.rooms.write")
	session, err := authService.Login(ctx, "bot-test-admin", password, "127.0.0.1", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, body any, token, csrf string, want int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(method, "/admin/api/live/bot/"+path, bytes.NewReader(raw))
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		r.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		httpx.RequestContext(mux).ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		var result struct{ Data map[string]any }
		if err = json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	token, csrf := session.Token, session.CSRFToken
	call("GET", "settings", nil, "", "", 401)
	call("GET", "settings", nil, token, "", 403)
	call("GET", "phrases", nil, token, "", 403)
	grant("live.bot.read")
	get := func(path string) map[string]any { return call("GET", path, nil, token, "", 200) }
	post := func(path string, body any, want int) map[string]any {
		return call("POST", path, body, token, csrf, want)
	}
	speed := func(minutes, version int) botSettings {
		return botSettings{IntervalMinutes: minutes, Version: int64(version)}
	}
	if get("settings")["interval_minutes"] != float64(1) || get("phrases?page_size=10")["total"] != float64(1000) {
		t.Fatal("wrong defaults")
	}
	post("settings", speed(2, 1), 403)
	post("phrases", nil, 403)
	post("phrases/1", nil, 403)
	revoke("live.bot.read")
	grant("live.bot.settings.write")
	get("settings")
	get("phrases")
	post("phrases", nil, 403)
	post("phrases/1", nil, 403)
	call("POST", "settings", speed(2, 1), token, "", 403)
	post("settings", speed(0, 1), 400)
	post("settings", speed(1441, 1), 400)
	if post("settings", speed(2, 1), 200)["version"] != float64(2) {
		t.Fatal("interval version not advanced")
	}
	post("settings", speed(3, 1), 409)
	post("settings", speed(3, 2), 200)
	if get("settings")["interval_minutes"] != float64(3) {
		t.Fatal("interval not persisted")
	}
	post("settings", speed(1, 3), 200)
	revoke("live.bot.settings.write")
	grant("live.bot.phrases.write")
	get("settings")
	get("phrases")
	post("settings", speed(2, 4), 403)
	phrase := func(body string, enabled bool, version int) map[string]any {
		return map[string]any{"body": body, "enabled": enabled, "version": version}
	}
	post("phrases", phrase(strings.Repeat("字", 121), true, 0), 400)
	post("phrases", phrase(" ", false, 0), 400)
	created := post("phrases", phrase(" QA%_初稿 ", false, 0), 200)
	id := created["id"].(string)
	if created["body"] != "QA%_初稿" || get("phrases?enabled=0&q=%25_")["total"] != float64(1) {
		t.Fatal("filtered draft missing")
	}
	post("phrases", phrase("QA%_初稿", true, 0), 409)
	path := "phrases/" + id
	post(path, phrase("QA终稿", true, 1), 200)
	post(path, phrase("过期编辑", false, 1), 409)
	if get("phrases?enabled=1&q=QA")["total"] != float64(1) {
		t.Fatal("new text missing")
	}
	post(path, phrase("QA终稿", false, 2), 200)
	if get("phrases?enabled=1&q=QA")["total"] != float64(0) {
		t.Fatal("disabled phrase still active")
	}
	revoke("live.bot.phrases.write")
	call("GET", "settings", nil, token, "", 403)
	call("GET", "phrases", nil, token, "", 403)
	post(path, phrase("QA终稿", true, 3), 403)
	var audit int
	if err = db.QueryRow("SELECT COUNT(*) FROM audit_logs WHERE action LIKE 'live.bot.%' AND actor_id=?", actor).Scan(&audit); err != nil || audit != 6 {
		t.Fatalf("audit count %d: %v", audit, err)
	}
}
