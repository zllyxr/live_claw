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
	// Two differently sized rooms, with an existing cooldown from the old speed.
	// Include a mute/kick gap in the smaller room. Its other accounts must keep talking.
	exec("UPDATE live_audience_pool SET room_id=1 WHERE user_id BETWEEN 101 AND 150")
	var keys []string
	for uid := 101; uid <= 300; uid++ {
		keys = append(keys, "livebot:last:"+strconv.Itoa(uid))
	}
	keys = append(keys, "livebot:last:2")
	// Existing installations recorded actual timestamps only.
	for _, key := range keys {
		if err := cache.Del(ctx, strings.Replace(key, "livebot:last:", "livebot:scheduled:", 1)).Err(); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() []int64 {
		t.Helper()
		values, err := cache.MGet(ctx, keys...).Result()
		if err != nil {
			t.Fatal(err)
		}
		stamps := make([]int64, len(values))
		for i, value := range values {
			stamp, err := strconv.ParseInt(value.(string), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			stamps[i] = stamp
		}
		return stamps
	}
	// Each stage starts at a cycle boundary. Allow one cycle for a speed or roster
	// change to rephase, then observe two complete cycles including the minute boundaries.
	for _, stage := range []struct{ startMinute, minutes int64 }{{108, 2}, {114, 3}, {123, 1}} {
		period := stage.minutes * 60
		exec("UPDATE live_bot_settings SET interval_minutes=? WHERE id=1", stage.minutes)
		var previous []int64
		for cycle := int64(0); cycle < 3; cycle++ {
			start := stage.startMinute*60 + cycle*period
			for sec := start; sec < start+period; sec++ {
				tick(b, sec/60, sec%60, sec%60)
			}
			current := snapshot()
			if cycle > 0 {
				var rooms [2][]int64
				for i, stamp := range current {
					if stamp < start || stamp >= start+period {
						t.Fatalf("missing sender index %d for %d min", i, stage.minutes)
					}
					if cycle == 2 && stamp-previous[i] != period {
						t.Fatalf("incorrect individual gap %d", stamp-previous[i])
					}
					room := 0
					if i >= 50 && i < 200 {
						room = 1
					}
					rooms[room] = append(rooms[room], stamp-start)
				}
				for room, offsets := range rooms {
					// Room 2 has 150 eligible accounts. Check the visible volume per minute,
					// as well as the interval between publications from the same account.
					if room == 1 {
						perMinute := make([]int, stage.minutes)
						for _, offset := range offsets {
							perMinute[offset/60]++
						}
						for _, count := range perMinute {
							if want := 150 / int(stage.minutes); count != want {
								t.Fatalf("at %d min/account room sent %v per minute, want %d each", stage.minutes, perMinute, want)
							}
						}
						if cycle == 2 {
							t.Logf("150-account room, %d min/account: %v comments per minute", stage.minutes, perMinute)
						}
					}
					slices.Sort(offsets)
					maxGap := period + offsets[0] - offsets[len(offsets)-1]
					for i := 1; i < len(offsets); i++ {
						maxGap = max(maxGap, offsets[i]-offsets[i-1])
					}
					if maxGap > 2*((period+int64(len(offsets))-1)/int64(len(offsets))) {
						t.Fatalf("room %d at %d minutes had a %d-second gap", room, stage.minutes, maxGap)
					}
				}
			}
			previous = current
			// Rolling restart leaves room phases and the per-account deduplication intact.
			b = New(runtime, cache)
		}
	}
	// A new account with the first seat in room 2 gets phase zero. A delayed
	// publication should keep the actual minimum interval and retry its due slot.
	exec("UPDATE live_bot_settings SET interval_minutes=3 WHERE id=1")
	exec("UPDATE live_audience_pool SET room_id=2 WHERE user_id=6")
	tick(b, 126, 45, 0)
	tick(b, 129, 0, 0)
	if cache.HExists(ctx, "livebot:sent:129", "6").Val() {
		t.Fatal("sent early after a delayed tick")
	}
	tick(b, 129, 45, 45)
	if !cache.HExists(ctx, "livebot:sent:129", "6").Val() {
		t.Fatal("late slot missed its next deadline")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("viewer received a room message after leaving")
	}

}
