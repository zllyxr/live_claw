package admin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestTransactionPasswordRevealIntegration(t *testing.T) {
	setupDSN, runtimeDSN := os.Getenv("CLAW_TEST_MYSQL_DSN"), os.Getenv("CLAW_TEST_ADMIN_MYSQL_DSN")
	if setupDSN == "" || runtimeDSN == "" {
		t.Skip("requires isolated setup and restricted administrator DSNs")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, setupDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	runtime, err := database.Open(ctx, runtimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	exec := func(query string, args ...any) sql.Result {
		t.Helper()
		result, err := db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	const adminPassword = "CurrentAdminFixture!9"
	const otherPassword = "OtherAdminFixture!7"
	const transactionPassword = " Tx<&界1! "
	passwordHash, err := adminauth.HashPassword(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	otherHash, err := adminauth.HashPassword(otherPassword)
	if err != nil {
		t.Fatal(err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	actor, _ := exec("INSERT INTO admin_users(username,password_hash) VALUES(?,?)", "reveal_"+suffix, passwordHash).LastInsertId()
	other, _ := exec("INSERT INTO admin_users(username,password_hash) VALUES(?,?)", "other_"+suffix, otherHash).LastInsertId()
	role, _ := exec("INSERT INTO admin_roles(role_key,name) VALUES(?,'Reveal fixture')", "reveal_"+suffix).LastInsertId()
	userID, _ := exec("INSERT INTO users(username,password_hash,withdraw_password) VALUES(?,?,?)", "reveal_"+suffix, passwordHash, transactionPassword).LastInsertId()
	exec("INSERT INTO admin_user_roles(admin_user_id,role_id) VALUES(?,?)", actor, role)
	grant := func(key string) {
		exec("INSERT IGNORE INTO admin_role_permissions(role_id,permission_id) SELECT ?,id FROM admin_permissions WHERE permission_key=?", role, key)
	}
	grant("users.read")
	grant("users.write")
	defer func() {
		db.Exec("DELETE FROM audit_logs WHERE actor_type=1 AND actor_id IN (?,?)", actor, other)
		db.Exec("DELETE FROM admin_sessions WHERE admin_user_id IN (?,?)", actor, other)
		db.Exec("DELETE FROM admin_user_roles WHERE admin_user_id=?", actor)
		db.Exec("DELETE FROM admin_role_permissions WHERE role_id=?", role)
		db.Exec("DELETE FROM admin_roles WHERE id=?", role)
		db.Exec("DELETE FROM admin_users WHERE id IN (?,?)", actor, other)
		db.Exec("DELETE FROM users WHERE id=?", userID)
	}()
	authService := adminauth.New(runtime)
	session, err := authService.Login(ctx, "reveal_"+suffix, adminPassword, "127.0.0.1", "reveal-test")
	if err != nil {
		t.Fatal(err)
	}
	newMux := func() http.Handler {
		h := &Handler{db: runtime, auth: adminauth.New(runtime), static: http.NotFoundHandler()}
		mux := http.NewServeMux()
		h.Register(mux)
		return httpx.RequestContext(mux)
	}
	mux := newMux()
	path := "/admin/api/users/" + strconv.FormatInt(userID, 10) + "/transaction-password/reveal"
	call := func(method, path, password, token, csrf, agent string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"admin_password": password})
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("User-Agent", agent)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status %d, want %d", w.Code, want)
		}
		var result struct {
			Data struct {
				UserID   string `json:"user_id"`
				Password string `json:"password"`
			}
		}
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		if want == 200 {
			if result.Data.Password != transactionPassword || result.Data.UserID != strconv.FormatInt(userID, 10) {
				t.Fatal("incorrect revealed value or user")
			}
			if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("Pragma") != "no-cache" {
				t.Fatal("credential response permits caching")
			}
		} else if result.Data.Password != "" {
			t.Fatal("denied request exposed a password")
		}
		if strings.Contains(w.Body.String(), adminPassword) || strings.Contains(w.Body.String(), otherPassword) || strings.Contains(w.Body.String(), passwordHash) {
			t.Fatal("response exposed an administrator credential")
		}
	}
	post := func(password string) *httptest.ResponseRecorder {
		return call("POST", path, password, session.Token, session.CSRFToken, "reveal-test")
	}
	check(call("POST", path, adminPassword, "", "", ""), 401)
	check(post(adminPassword), 403) // users.write alone never permits revealing secrets.
	grant("users.transaction_password.read")
	check(call("POST", path, adminPassword, session.Token, "", ""), 403)
	check(call("GET", path, adminPassword, session.Token, session.CSRFToken, ""), 405)
	check(post(""), 400)
	check(post(strings.Repeat("x", 513)), 400)
	check(post(otherPassword), 403) // Another administrator's valid password cannot authorize this session.
	check(post(adminPassword), 200)
	check(post(""), 400) // A successful reveal grants no reusable unlock.
	list := call("GET", "/admin/api/users?q=reveal_"+suffix, "", session.Token, "", "")
	if list.Code != 200 || strings.Contains(list.Body.String(), `"withdraw_password"`) || strings.Contains(list.Body.String(), `"password"`) {
		t.Fatal("ordinary user listing exposed password fields")
	}
	var auditCount int
	err = db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor_type=1 AND actor_id=? AND action='user.transaction_password.reveal'
 AND resource_type='user' AND resource_id=? AND JSON_EXTRACT(after_data,'$.revealed')=true AND before_data=CAST('null' AS JSON)`, actor, userID).Scan(&auditCount)
	if err != nil || auditCount != 1 {
		t.Fatal("missing successful reveal audit")
	}
	check(call("POST", path, adminPassword, session.Token, session.CSRFToken, strings.Repeat("x", 700)), 500)
	exec("UPDATE users SET withdraw_password=NULL WHERE id=?", userID)
	check(post(adminPassword), 409)
	exec("UPDATE users SET withdraw_pin_hash=? WHERE id=?", passwordHash, userID)
	check(post(adminPassword), 409)
	exec("UPDATE users SET withdraw_password=?,withdraw_pin_hash=NULL WHERE id=?", transactionPassword, userID)
	check(call("POST", "/admin/api/users/9223372036854775807/transaction-password/reveal", adminPassword, session.Token, session.CSRFToken, ""), 404)
	exec("DELETE FROM audit_logs WHERE actor_id=? AND action='user.transaction_password.reauth_failed'", actor)
	results := make(chan int, 6)
	for i := 0; i < 6; i++ {
		go func() { results <- post("incorrect").Code }()
	}
	counts := map[int]int{}
	for i := 0; i < 6; i++ {
		counts[<-results]++
	}
	if counts[403] != 4 || counts[429] != 2 {
		t.Fatalf("concurrent throttle counts: %v", counts)
	}
	mux = newMux() // Persistent limit survives a fresh handler/session-independent state.
	check(post(adminPassword), 429)
	exec("UPDATE audit_logs SET created_at=NOW()-INTERVAL 16 MINUTE WHERE actor_id=? AND action='user.transaction_password.reauth_failed'", actor)
	check(post(adminPassword), 200)
	exec("UPDATE admin_users SET password_hash=? WHERE id=?", otherHash, actor)
	check(post(adminPassword), 403)
	check(post(otherPassword), 200)
	exec("UPDATE admin_sessions SET revoked_at=NOW() WHERE admin_user_id=?", actor)
	check(post(otherPassword), 401)
	exec("UPDATE admin_sessions SET revoked_at=NULL WHERE admin_user_id=?", actor)
	exec("UPDATE admin_users SET status=0 WHERE id=?", actor)
	check(post(otherPassword), 401)
	rows, err := db.Query("SELECT COALESCE(CAST(before_data AS CHAR),''),COALESCE(CAST(after_data AS CHAR),'') FROM audit_logs WHERE actor_type=1 AND actor_id=?", actor)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var before, after string
		if err := rows.Scan(&before, &after); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{transactionPassword, adminPassword, otherPassword, passwordHash} {
			if strings.Contains(before+after, secret) {
				t.Fatal("audit contains a credential")
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
