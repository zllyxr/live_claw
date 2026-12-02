package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/home"
	"github.com/zllyxr/live_claw/backend/internal/live"
	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
)

// This test seeds the requested full pool. Supply dedicated empty, migrated fixture databases only.
func TestLiveAudiencePoolLifecycle(t *testing.T) {
	ctx := context.Background()
	open := func(key string) *sql.DB {
		dsn := os.Getenv(key)
		if dsn == "" {
			t.Skip("requires dedicated live audience fixture")
		}
		db, err := database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open("CLAW_TEST_AUDIENCE_ADMIN_DSN")
	runtime := open("CLAW_TEST_AUDIENCE_API_DSN")
	exec := func(query string, args ...any) int64 {
		t.Helper()
		r, e := db.Exec(query, args...)
		if e != nil {
			t.Fatal(e)
		}
		id, _ := r.LastInsertId()
		return id
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if e := db.QueryRow(query, args...).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	if count("SELECT COUNT(*) FROM live_audience_pool") != 0 || count("SELECT COUNT(*) FROM users") != 0 {
		t.Fatal("fixture database must be empty")
	}
	t.Cleanup(func() {
		for _, q := range []string{
			"DELETE FROM im_conversation_members WHERE conversation_id IN ('qa_first','qa_second')",
			"DELETE FROM im_conversations WHERE id IN ('qa_first','qa_second')",
			"DELETE FROM douyin_room_profiles WHERE live_room_id IN (SELECT id FROM live_rooms WHERE room_no IN ('qa_first','qa_second'))",
			"DELETE FROM live_rooms WHERE room_no IN ('qa_first','qa_second')",
			"DELETE FROM live_audience_pool",
			"DELETE FROM users WHERE username IN ('first','second','third','standbyhost') OR (is_virtual=1 AND password_hash='!live-audience')",
			"DELETE FROM media_assets WHERE bucket='claw-public' AND object_key IN ('audience/avatars/qa-1.jpg','audience/avatars/qa-2.jpg')",
			"DELETE FROM audit_logs WHERE action IN ('live.audience.generate','live.audience.rename')",
		} {
			if _, e := db.Exec(q); e != nil {
				t.Error(e)
			}
		}
	})
	for _, key := range []string{"qa-1.jpg", "qa-2.jpg"} {
		exec(`INSERT INTO media_assets(bucket,object_key,media_type,mime_type,size_bytes,width,height,sha256)
  VALUES('claw-public',?,'image','image/jpeg',8,2,2,REPEAT('0',64))`, liveaudience.AvatarPrefix+key)
	}
	host := exec("INSERT INTO users(username,password_hash) VALUES('first','disabled')")
	host2 := exec("INSERT INTO users(username,password_hash) VALUES('second','disabled')")
	viewer := exec("INSERT INTO users(username,password_hash) VALUES('third','disabled')")
	room := func(uid int64, no string) int64 {
		id := exec("INSERT INTO live_rooms(room_no,host_user_id,provider_room_id,provider_page,status) VALUES(?,?,?,'https://live.douyin.com/12345',1)", no, uid, no)
		exec("INSERT INTO douyin_room_profiles(live_room_id,verify_status) VALUES(?,1)", id)
		return id
	}
	first := room(host, "qa_first")
	second := room(host2, "qa_second")
	h := &Handler{db: db}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			done <- h.ensureLiveAudience(httptest.NewRequest("POST", "/admin/api/live/audience-pool", nil))
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if count("SELECT COUNT(*) FROM live_audience_pool") != 10000 || count("SELECT COUNT(*) FROM audit_logs WHERE action='live.audience.generate'") != 1 {
		t.Fatal("duplicate generation or incomplete pool")
	}
	if count("SELECT COUNT(*) FROM live_audience_pool p JOIN users u ON u.id=p.user_id WHERE u.avatar_asset_id>0") != 10000 {
		t.Fatal("generated viewer missing a photo")
	}
	if count("SELECT COUNT(DISTINCT u.nickname) FROM live_audience_pool p JOIN users u ON u.id=p.user_id WHERE u.nickname NOT REGEXP '[0-9]'") != liveaudience.PoolSize {
		t.Fatal("audience nicknames should be distinct without numeric suffixes")
	}
	exec("UPDATE users SET nickname='云帆00001' WHERE username='live_viewer_00001'")
	exec("UPDATE users SET nickname='我的手写名字' WHERE username='live_viewer_00002'")
	exec("UPDATE users SET nickname='云帆00001' WHERE id=?", viewer)
	for range 2 {
		if err := h.ensureLiveAudience(httptest.NewRequest("POST", "/admin/api/live/audience-pool", nil)); err != nil {
			t.Fatal(err)
		}
	}
	if count("SELECT COUNT(*) FROM users WHERE username='live_viewer_00001' AND nickname NOT REGEXP '[0-9]'") != 1 ||
		count("SELECT COUNT(*) FROM users WHERE username='live_viewer_00002' AND nickname='我的手写名字'") != 1 ||
		count("SELECT COUNT(*) FROM users WHERE id=? AND nickname='云帆00001'", viewer) != 1 ||
		count("SELECT COUNT(*) FROM audit_logs WHERE action='live.audience.rename'") != 1 {
		t.Fatal("legacy nickname update did not respect account identity, custom names or retries")
	}
	exec("INSERT INTO users(username,password_hash,is_virtual) VALUES('standbyhost','!',1)")
	for _, tc := range []struct {
		query string
		total int
	}{
		{"", 10004}, {"account_type=live", 3}, {"account_type=real", 3},
		{"account_type=audience&page=2&page_size=10", 10000}, {"account_type=live&q=third", 0},
		{"account_type=live&q=first", 1}, {"account_type=real&q=first", 1},
		{"account_type=audience&q=我的手写名字", 1}, {"account_type=real&q=我的手写名字", 0},
		{"account_type=audience&q=first", 0}, {"account_type=audience&status=2", 0},
	} {
		rec := httptest.NewRecorder()
		h.listUsers(rec, httptest.NewRequest("GET", "/admin/api/users?"+tc.query, nil))
		var result struct {
			Data struct {
				Total int
				Items []adminUserListItem
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 200 || result.Data.Total != tc.total {
			t.Fatalf("user filter %q: status %d total %d, expected %d", tc.query, rec.Code, result.Data.Total, tc.total)
		}
		for _, user := range result.Data.Items {
			if (user.IsAudienceAccount && (user.IsLiveAccount || !user.IsVirtual)) ||
				(user.Username == "first" && (user.IsVirtual || !user.IsLiveAccount)) ||
				(user.Username == "standbyhost" && (!user.IsVirtual || !user.IsLiveAccount)) {
				t.Fatalf("incorrect account flags for %s", user.Username)
			}
		}
	}
	if n, err := liveaudience.AssignMissingAvatars(ctx, db); err != nil || n != 0 {
		t.Fatalf("repeat photo assignment: %d, %v", n, err)
	}
	if err := liveaudience.Reconcile(ctx, runtime); err != nil {
		t.Fatal(err)
	}
	s := live.New(runtime, nil, "")
	roster := func(uid int64, no string) map[string]any {
		t.Helper()
		v, e := s.Users(ctx, uid, no, 0)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	a, b := roster(host, "qa_first"), roster(host2, "qa_second")
	ids := map[string]bool{}
	for _, r := range []map[string]any{a, b} {
		n := r["virtual_count"].(int)
		if n < 50 || n > 200 || r["nums"] != strconv.Itoa(n+1) {
			t.Fatalf("bad audience counts %v", r["nums"])
		}
		for _, u := range r["userlist"].([]map[string]any)[1:] {
			id := u["id"].(string)
			if ids[id] || u["is_virtual"] != true {
				t.Fatal("duplicate or non-virtual assignment")
			}
			if u["avatar"] == "" || u["avatar_thumb"] != u["avatar"] {
				t.Fatal("missing viewer photo in room roster")
			}
			ids[id] = true
		}
	}
	if !reflect.DeepEqual(a, roster(host, "qa_first")) {
		t.Fatal("refresh changed assignment")
	}
	// The player reads vip.type on entry to decide whether to start its ten-second trial.
	exec("UPDATE users SET vip_level=18 WHERE id=?", host)
	for _, tc := range []struct {
		manual, earned int
		want           string
	}{
		{0, 0, "0"}, {2, 0, "1"}, {0, 4, "1"}, {0, 0, "0"},
	} {
		exec("UPDATE users SET vip_level=?, recharge_vip_level=? WHERE id=?", tc.manual, tc.earned, viewer)
		got, e := s.Enter(ctx, viewer, host, "qa_first")
		if e != nil || got["real_count"] != 1 {
			t.Fatalf("real viewer join: %v", e)
		}
		if !reflect.DeepEqual(got["vip"], map[string]string{"type": tc.want}) {
			t.Fatalf("viewer VIP levels (%d,%d): got %v, want vip.type %s", tc.manual, tc.earned, got["vip"], tc.want)
		}
	}
	if got, e := s.Hot(ctx, 1, 6); e != nil || len(got) != 2 {
		t.Fatalf("hot rooms: %v", e)
	} else {
		for _, r := range got {
			expected := roster(rid(t, r["uid"]), r["stream"].(string))
			if r["nums"] != expected["nums"] {
				t.Fatal("hot count differs")
			}
		}
	}
	if dash, e := home.NewSQLLoader(runtime, "").LiveRooms(ctx); e != nil || len(dash) != 2 {
		t.Fatalf("home rooms: %v", e)
	} else {
		for _, r := range dash {
			if r.OnlineCount != r.VirtualCount+r.RealCount+1 || r.VirtualCount < 50 || r.VirtualCount > 200 {
				t.Fatal("dashboard count differs")
			}
		}
	}
	// Resizing an existing broadcast keeps its real viewer's presence intact.
	for _, target := range []int{200, 50} {
		exec("UPDATE live_audience_sessions SET target=? WHERE room_id=?", target, first)
		if err := liveaudience.Reconcile(ctx, runtime); err != nil {
			t.Fatal(err)
		}
		got := roster(host, "qa_first")
		if got["virtual_count"] != target || got["real_count"] != 1 {
			t.Fatalf("resized audience: virtual=%v real=%v", got["virtual_count"], got["real_count"])
		}
	}
	exec("UPDATE live_viewer_presence SET seen_at=NOW()-INTERVAL 3 MINUTE WHERE user_id=?", viewer)
	if roster(host, "qa_first")["real_count"] != 0 {
		t.Fatal("stale real viewer")
	}
	if got, e := s.Users(ctx, host, "qa_first", viewer); e != nil || got["real_count"] != 1 {
		t.Fatalf("heartbeat %v", e)
	}
	if e := s.Leave(ctx, viewer, host, "qa_first"); e != nil || roster(host, "qa_first")["real_count"] != 0 {
		t.Fatalf("leave %v", e)
	}
	// Close both and reopen concurrently under the runtime privilege matrix.
	exec("UPDATE live_rooms SET status=0")
	if e := liveaudience.Reconcile(ctx, runtime); e != nil {
		t.Fatal(e)
	}
	if count("SELECT COUNT(*) FROM live_audience_pool WHERE room_id IS NOT NULL") != 0 {
		t.Fatal("offline seats not released")
	}
	if _, err := s.Users(ctx, host, "qa_first", 0); !errors.Is(err, live.ErrRoomNotFound) {
		t.Fatalf("offline roster %v", err)
	}
	for _, id := range []int64{first, second} {
		go func() {
			tx, e := runtime.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if e == nil {
				defer tx.Rollback()
				_, e = tx.Exec("UPDATE live_rooms SET status=1 WHERE id=?", id)
				if e == nil {
					e = liveaudience.SyncRoom(ctx, tx, id, true)
				}
				if e == nil {
					e = tx.Commit()
				}
			}
			done <- e
		}()
	}
	for range 2 {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	if count("SELECT COUNT(*) FROM live_audience_pool WHERE room_id IS NOT NULL") != count("SELECT SUM(target) FROM live_audience_sessions") {
		t.Fatal("concurrent rooms underfilled")
	}
	if reflect.DeepEqual(b["userlist"], roster(host2, "qa_second")["userlist"]) && reflect.DeepEqual(a["userlist"], roster(host, "qa_first")["userlist"]) {
		t.Fatal("both rooms reopened with the same roster")
	}
}

func rid(t *testing.T, raw any) int64 {
	t.Helper()
	id, e := strconv.ParseInt(raw.(string), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	return id
}
