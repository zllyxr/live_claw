package livebot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/zllyxr/live_claw/backend/internal/auth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/im"
)

// The dedicated fixture is migrated and empty, with the production IM grants.
func TestLiveBotRoomDelivery(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_BOT_FIXTURE_DSN")
	if dsn == "" {
		t.Skip("requires a disposable bot database and Redis")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	runtime, err := database.Open(ctx, os.Getenv("CLAW_TEST_BOT_IM_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	cache := redis.NewClient(&redis.Options{Network: "unix", Addr: os.Getenv("CLAW_TEST_BOT_REDIS_SOCKET")})
	defer cache.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if e := db.QueryRow(q).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	if count("SELECT COUNT(*) FROM users") != 0 || count("SELECT COUNT(DISTINCT body) FROM live_bot_phrases WHERE enabled=1") != 1000 {
		t.Fatal("unexpected fixture or seed")
	}
	exec("INSERT INTO users(id,username,nickname,password_hash,is_virtual) VALUES(1,'host','主播','!',0),(2,'botA','云朵','!',1),(3,'botB','茶盏','!',1),(4,'real','观众','!',0),(5,'disabled','停用','!',1),(6,'away','未分配','!',1)")
	exec("UPDATE users SET status=2 WHERE id=5")
	exec("INSERT INTO live_rooms(id,room_no,host_user_id,title,provider_room_id,provider_page,status) VALUES(1,'botroom',1,'fixture','one','',1),(2,'otherroom',1,'other','two','',1)")
	exec("INSERT INTO live_audience_sessions(room_id,target) VALUES(1,50)")
	exec("INSERT INTO live_audience_pool(seat,user_id,room_id) VALUES(1,2,1),(2,3,1),(3,4,1),(4,5,1),(5,6,NULL)")
	exec("INSERT INTO im_conversations(id,conversation_type,title,status,created_by) VALUES('botroom',3,'fixture',1,1),('otherroom',3,'other',1,1)")
	exec("INSERT INTO im_conversation_members(conversation_id,user_id,role,member_status) VALUES('botroom',1,100,1),('botroom',4,10,1)")
	const token = "livebot-websocket-test"
	hash := sha256.Sum256([]byte(token))
	exec("INSERT INTO user_sessions(id,user_id,token_hash,expires_at) VALUES('viewer-session',4,?,NOW()+INTERVAL 1 HOUR)", hex.EncodeToString(hash[:]))
	mux := http.NewServeMux()
	im.NewHandler(im.New(runtime, cache), auth.New(runtime, auth.Options{}), cache).Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	connect := func(room, want string) *websocket.Conn {
		t.Helper()
		conn, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/im?live_room="+room, nil)
		if e != nil {
			t.Fatal(e)
		}
		if e = conn.WriteJSON(map[string]any{"type": "auth", "uid": "4", "token": token}); e != nil {
			t.Fatal(e)
		}
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		var result struct{ Type string }
		if e = conn.ReadJSON(&result); e != nil || result.Type != want {
			t.Fatalf("socket %s: %s %v", room, result.Type, e)
		}
		return conn
	}
	conn := connect("botroom", "ready")
	defer conn.Close()
	connect("otherroom", "error").Close()
	tick := func(b *Bot, minute int64, second, start int64) {
		t.Helper()
		if e := b.tick(ctx, time.Unix(minute*60+second, 0), start); e != nil {
			t.Fatal(e)
		}
	}
	markers := func(minute string) int64 { return cache.HLen(ctx, "livebot:sent:"+minute).Val() }
	receive := func(uid int64) string {
		t.Helper()
		var event struct {
			Type string
			Data im.Message
		}
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if e := conn.ReadJSON(&event); e != nil {
			t.Fatal(e)
		}
		msg := event.Data
		if event.Type != "message" || msg.ConversationID != "botroom" || msg.SenderUserID != uid || msg.Metadata["kind"] != "live_bot" || msg.SenderName == "" {
			t.Fatalf("wrong bot chat %+v", msg)
		}
		var content struct {
			Msg []struct {
				Method  string `json:"_method_"`
				MsgType string
				Ct      string
			}
		}
		if e := json.Unmarshal([]byte(msg.TextContent), &content); e != nil || len(content.Msg) != 1 || content.Msg[0].Method != "SendMsg" || content.Msg[0].MsgType != "2" || content.Msg[0].Ct == "" {
			t.Fatalf("invalid chat text: %s", msg.TextContent)
		}
		return content.Msg[0].Ct
	}
	b := New(runtime, cache)
	tick(b, 100, 0, 0)
	first := receive(2)
	// Retry the same minute through an independent process. Overlapping slots still publish once per account.
	tick(New(runtime, cache), 100, 0, 0)
	tick(b, 100, 59, 0)
	if second := receive(3); second == first {
		t.Fatal("unexpected repeated phrase before exhausting the deck")
	}
	if markers("100") != 2 {
		t.Fatal("incorrect eligible senders")
	}
	exec("UPDATE live_bot_phrases SET enabled=0")
	exec("UPDATE live_bot_phrases SET enabled=1,body='更新后的话术' WHERE id=1")
	exec("INSERT INTO live_moderation_actions(live_room_id,target_user_id,action_type,actor_type,actor_id) VALUES(1,2,'mute',2,1)")
	tick(b, 101, 59, 0)
	if receive(3) != "更新后的话术" || markers("101") != 1 {
		t.Fatal("mute or edited phrase not applied")
	}
	exec("INSERT INTO live_moderation_actions(live_room_id,target_user_id,action_type,actor_type,actor_id) VALUES(1,2,'unmute',2,1),(1,3,'kick',2,1)")
	tick(b, 102, 59, 0)
	receive(2)
	if markers("102") != 1 {
		t.Fatal("unmute or kick not applied")
	}
	exec("UPDATE live_rooms SET status=0 WHERE id=1")
	tick(b, 103, 59, 0)
	if markers("103") != 0 {
		t.Fatal("offline room sent chat")
	}
	exec("UPDATE live_rooms SET status=1 WHERE id=1")
	exec("UPDATE live_bot_phrases SET enabled=0")
	tick(b, 104, 59, 0)
	if markers("104") != 0 || count("SELECT COUNT(*) FROM im_messages") != 0 {
		t.Fatal("disabled phrases or transient message handling failed")
	}
	// A second room with 200 assigned accounts exercises every second of a full minute.
	exec("UPDATE live_bot_phrases SET enabled=1")
	exec("INSERT INTO live_audience_sessions(room_id,target) VALUES(2,200)")
	exec(`INSERT INTO users(id,username,password_hash,is_virtual)
		WITH RECURSIVE n AS (SELECT 101 AS i UNION ALL SELECT i+1 FROM n WHERE i<300)
		SELECT i,CONCAT('participant',i),'!',1 FROM n`)
	exec("INSERT INTO live_audience_pool(seat,user_id,room_id) SELECT id,id,2 FROM users WHERE id BETWEEN 101 AND 300")
	exec("UPDATE im_conversation_members SET member_status=2 WHERE conversation_id='botroom' AND user_id=4")
	for second := int64(0); second < 60; second++ {
		tick(b, 106, second, second)
	}
	if markers("106") != 201 {
		t.Fatalf("full minute had %d senders, want 200 in the second room and one in the first", markers("106"))
	}
	// Existing accounts keep their individual slot when a longer or shorter interval is saved.
	// Use the actual Redis publication markers, across both rooms and fresh worker instances.
	for _, phase := range []struct {
		minute, minutes int64
		want            bool
	}{
		{107, 2, false}, {108, 2, true}, {109, 2, false},
		{110, 3, false}, {111, 3, true}, {112, 3, false}, {113, 3, false}, {114, 3, true},
		{115, 1, true},
	} {
		exec("UPDATE live_bot_settings SET interval_minutes=? WHERE id=1", phase.minutes)
		tick(b, phase.minute, 59, 0)
		tick(New(runtime, cache), phase.minute, 59, 0)
		key := "livebot:sent:" + strconv.FormatInt(phase.minute, 10)
		got := cache.HKeys(ctx, key).Val()
		if phase.want {
			reference := cache.HKeys(ctx, "livebot:sent:106").Val()
			slices.Sort(got)
			slices.Sort(reference)
			if len(reference) != 201 || !slices.Equal(got, reference) {
				t.Fatalf("minute %d: wrong per-account recipients, got %d", phase.minute, len(got))
			}
		} else if len(got) != 0 {
			t.Fatalf("minute %d: early dispatch to %d accounts", phase.minute, len(got))
		}
	}
	// A newly assigned account starts in its seat's phase, then repeats at the same second.
	exec("UPDATE live_bot_settings SET interval_minutes=3 WHERE id=1")
	exec("UPDATE live_audience_pool SET room_id=2 WHERE user_id=6")
	for minute := int64(116); minute <= 120; minute++ {
		for second := int64(0); second < 60; second++ {
			tick(b, minute, second, second)
			sent, err := cache.HExists(ctx, "livebot:sent:"+strconv.FormatInt(minute, 10), "6").Result()
			if err != nil || sent != (minute%3 == 0 && second >= 4) {
				t.Fatalf("first dispatch phase at %d:%d, sent %v, error %v", minute, second, sent, err)
			}
		}
	}
	// A stall can publish a slot late. Measure cooldown from that actual send.
	tick(b, 123, 45, 0)
	tick(b, 126, 4, 4)
	if cache.HExists(ctx, "livebot:sent:126", "6").Val() {
		t.Fatal("sent early after a delayed tick")
	}
	tick(b, 126, 45, 45)
	if !cache.HExists(ctx, "livebot:sent:126", "6").Val() {
		t.Fatal("late slot missed its next deadline")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("viewer received a room message after leaving")
	}

}
