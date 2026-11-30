package live

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/zllyxr/live_claw/backend/internal/home"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/migrations"
)

type mediaTransport func(*http.Request) (*http.Response, error)

func (f mediaTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mediaReply(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestProbePlaylistChecksMediaAndAlternateVariants(t *testing.T) {
	for _, tc := range []struct {
		name, root    string
		segmentStatus int
		data          string
		playable      bool
	}{
		{"master with alternative", "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=9000\nmissing.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=4000\nstream.m3u8", 206, "\x47\x00\x10", true},
		{"dead segment", "#EXTM3U\n#EXTINF:2,\nlatest.ts", 404, "gone", false},
		{"empty manifest", "#EXTM3U\n#EXT-X-VERSION:3", 200, "", false},
		{"ended", "#EXTM3U\n#EXTINF:2,\nlatest.ts\n#EXT-X-ENDLIST", 200, "ok", false},
		{"foreign segment", "#EXTM3U\n#EXTINF:2,\nhttps://untrusted.example/segment", 200, "ok", false},
		{"error document", "#EXTM3U\n#EXTINF:2,\nlatest.ts", 200, "<html>not found</html>", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(nil, nil, "https://example.test")
			s.client.Transport = mediaTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Hostname() != "pull.douyincdn.com" {
					t.Fatalf("unexpected media host")
				}
				switch req.URL.Path {
				case "/root.m3u8":
					return mediaReply(req, 200, tc.root), nil
				case "/stream.m3u8":
					return mediaReply(req, 200, "#EXTM3U\n#EXTINF:2,\nlatest.ts"), nil
				case "/latest.ts":
					if req.Header.Get("Range") != "bytes=0-511" {
						t.Fatal("missing bounded segment request")
					}
					return mediaReply(req, tc.segmentStatus, tc.data), nil
				default:
					return mediaReply(req, 404, ""), nil
				}
			})
			root, _ := url.Parse("https://pull.douyincdn.com/root.m3u8")
			if err := s.probePlaylist(context.Background(), root, 0, Douyin); (err == nil) != tc.playable {
				t.Fatalf("playability: %v", err)
			}
		})
	}
}

func TestMonitorOfflineLifecycleIntegration(t *testing.T) {
	for _, provider := range []string{Douyin, XVLive, Stripchat} {
		t.Run(provider, func(t *testing.T) { checkMonitorLifecycle(t, provider) })
	}
}
func checkMonitorLifecycle(t *testing.T, provider string) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires isolated MySQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) sql.Result {
		t.Helper()
		r, e := db.ExecContext(ctx, q, args...)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	no, err := idgen.New()
	if err != nil {
		t.Fatal(err)
	}
	user, _ := exec("INSERT INTO users(username,password_hash) VALUES(?,'unused')", no).LastInsertId()
	defer db.Exec("DELETE FROM users WHERE id=?", user)
	page := "https://live.douyin.com/" + no
	name := no
	if provider == XVLive {
		page, name, err = XVRoom(no)
		if err != nil {
			t.Fatal(err)
		}
	}
	id, _ := exec(`INSERT INTO live_rooms(room_no,host_user_id,provider,provider_room_id,provider_page,status)
       VALUES(?,?,?,?,?,1)`, no, user, provider, name, page).LastInsertId()
	defer db.Exec("DELETE FROM live_rooms WHERE id=?", id)
	if provider == Stripchat {
		page = "https://zh.stripchat.com/" + name
		exec("UPDATE live_rooms SET provider_page=?,direct_hls_url=? WHERE id=?", page, "https://edge.doppiocdn.com/room_720p.m3u8", id)
	}
	exec("INSERT INTO douyin_room_profiles(live_room_id,verify_status,verified_at) VALUES(?,1,NOW(3) - INTERVAL 1 DAY)", id)
	defer db.Exec("DELETE FROM douyin_room_profiles WHERE live_room_id=?", id)
	exec("INSERT INTO im_conversations(id,conversation_type,status) VALUES(?,3,1)", no)
	defer db.Exec("DELETE FROM im_conversations WHERE id=?", no)
	s := New(db, nil, "https://example.test")
	if runtimeDSN := os.Getenv("CLAW_TEST_LIVE_MYSQL_DSN"); runtimeDSN != "" {
		runtimeDB, e := database.Open(ctx, runtimeDSN)
		if e != nil {
			t.Fatal(e)
		}
		defer runtimeDB.Close()
		s = New(runtimeDB, nil, "https://example.test")
	}
	healthy := false
	s.client.Transport = mediaTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "live.douyin.com":
			return mediaReply(req, 200, `{"hd":"https://pull.douyincdn.com/room_720p.m3u8"}`), nil
		case "www.xvlivecams.com":
			data, _ := json.Marshal(map[string]string{"room_status": "public", "broadcaster_username": name, "hls_source": "https://edge.live.mmcdn.com/room_720p.m3u8"})
			wrapped, _ := json.Marshal(string(data))
			return mediaReply(req, 200, "window.initialRoomDossier = "+string(wrapped)+";"), nil
		case "pull.douyincdn.com", "edge.live.mmcdn.com", "edge.doppiocdn.com":
			var resp *http.Response
			if req.URL.Path == "/room_720p.m3u8" {
				resp = mediaReply(req, 200, "#EXTM3U\n#EXTINF:2,\nlatest.ts")
			} else if healthy {
				resp = mediaReply(req, 206, "\x47\x00\x01")
			} else {
				resp = mediaReply(req, 404, "")
			}
			resp.Header.Set("Access-Control-Allow-Origin", "*")
			return resp, nil
		default:
			return nil, errors.New("unexpected upstream")
		}
	})
	monitor := func() {
		t.Helper()
		if err = s.checkDueRooms(ctx, slog.Default()); err != nil {
			t.Fatal(err)
		}
	}
	states := func(wantRoom, wantProbe, wantChat int) {
		t.Helper()
		var r, p, c int
		e := db.QueryRow(`SELECT r.status,p.last_resolve_status,c.status FROM live_rooms r JOIN douyin_room_profiles p
			ON p.live_room_id=r.id JOIN im_conversations c ON c.id=r.room_no WHERE r.id=?`, id).Scan(&r, &p, &c)
		if e != nil || r != wantRoom || p != wantProbe || c != wantChat {
			t.Fatalf("states %d %d %d, error %v", r, p, c, e)
		}
	}
	age := func() {
		exec("UPDATE douyin_room_profiles SET last_resolved_at=NOW(3) - INTERVAL 61 SECOND WHERE live_room_id=?", id)
	}
	monitor()
	states(1, 2, 1)
	if _, e := s.Resolve(ctx, user, no, true); !errors.Is(e, ErrSourceUnavailable) {
		t.Fatal(e)
	}
	states(1, 2, 1)
	age()
	stale, e := s.Room(ctx, user, no)
	if e != nil {
		t.Fatal(e)
	}
	healthy = true
	monitor()
	states(1, 1, 1)
	src, e := s.Resolve(ctx, user, no, true)
	if e != nil || src.Provider != provider || src.RoomPage != page {
		t.Fatalf("source mismatch: %v", e)
	}
	dashboard, e := home.NewSQLLoader(db, "/media").LiveRooms(ctx)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, r := range dashboard {
		if r.ID == id && r.Provider == provider && r.Pull == page {
			found = true
		}
	}
	if !found {
		t.Fatal("online source missing from dashboard")
	}
	if applied, e := s.recordProbe(ctx, stale, Source{}, ErrSourceUnavailable); applied || e != nil {
		t.Fatalf("stale failure applied: %v %v", applied, e)
	}
	// The viewer disconnecting cancels their probe; it must never mark a room down.
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, e = s.Resolve(cancelled, user, no, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	states(1, 1, 1)
	healthy = false
	age()
	monitor()
	states(1, 2, 1)
	age()
	monitor()
	states(0, 2, 0)
	if _, e = s.Room(ctx, user, no); !errors.Is(e, ErrRoomNotFound) {
		t.Fatal(e)
	}
	if _, e = s.joinConversation(ctx, stale, user); !errors.Is(e, ErrRoomNotFound) {
		t.Fatal(e)
	}
	items, e := s.Hot(ctx, 1, 30)
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range items {
		if item["stream"] == no {
			t.Fatal("offline stream in live list")
		}
	}
	healthy = true
	monitor()
	states(0, 2, 0)
}
