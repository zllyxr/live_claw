package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/auth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestPublishedPostsAndVideosInAuthorFeed(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CLAW_TEST_MYSQL_DSN is not configured")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	runtime := db
	if dsn = os.Getenv("CLAW_TEST_API_MYSQL_DSN"); dsn != "" {
		runtime, err = database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { runtime.Close() })
	}
	server := &Server{db: runtime, auth: auth.New(runtime, auth.Options{}), logger: slog.Default(), mediaBaseURL: "/media"}
	exec := func(q string, args ...any) sql.Result {
		t.Helper()
		res, e := db.Exec(q, args...)
		if e != nil {
			t.Fatal(e)
		}
		return res
	}
	type member struct{ id, token string }
	newMember := func() member {
		key, e := idgen.New()
		if e != nil {
			t.Fatal(e)
		}
		id, e := exec("INSERT INTO users(username,password_hash) VALUES(?,'fixture')", key).LastInsertId()
		if e != nil {
			t.Fatal(e)
		}
		m := member{id: strconv.FormatInt(id, 10), token: "posts-" + key}
		sum := sha256.Sum256([]byte(m.token))
		exec("INSERT INTO user_sessions(id,user_id,token_hash,expires_at) VALUES(?,?,?,NOW()+INTERVAL 1 HOUR)", key, id, hex.EncodeToString(sum[:]))
		t.Cleanup(func() {
			for _, q := range []string{
				"DELETE sm FROM social_post_media sm JOIN social_posts p ON p.id=sm.post_id WHERE p.user_id=?",
				"DELETE FROM social_posts WHERE user_id=?", "DELETE FROM media_assets WHERE owner_user_id=?",
				"DELETE FROM user_sessions WHERE user_id=?", "DELETE FROM users WHERE id=?",
			} {
				if _, e := db.Exec(q, id); e != nil {
					t.Error(e)
				}
			}
		})
		return m
	}
	owner, other := newMember(), newMember()
	call := func(who member, service string, params url.Values, code int) []map[string]any {
		t.Helper()
		if params == nil {
			params = url.Values{}
		}
		params.Set("uid", who.id)
		params.Set("token", who.token)
		params.Set("service", service)
		r := httptest.NewRequest("POST", "/appapi/", strings.NewReader(params.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		server.compat(w, r)
		var body struct {
			Data struct {
				Code int
				Info []map[string]any
			}
		}
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || body.Data.Code != code {
			t.Fatalf("%s: expected %d, got %s", service, code, w.Body.String())
		}
		return body.Data.Info
	}
	asset := func(kind, file string) string {
		key := "posts/" + owner.id + "/" + file
		exec(`INSERT INTO media_assets(owner_user_id,bucket,object_key,media_type,mime_type,size_bytes,sha256)
			VALUES(?,'claw-public',?,?,?,1,REPEAT('a',64))`, owner.id, key, kind, kind+"/"+file)
		return "/media/" + key
	}
	image, video, audio := asset("image", "jpg"), asset("video", "mp4"), asset("audio", "mpeg")
	publish := func(kind string, args url.Values) map[string]any {
		args.Set("type", kind)
		return call(owner, "Dynamic.setDynamic", args, 0)[0]
	}
	text := publish("0", url.Values{"title": {"text"}})
	pic := publish("1", url.Values{"thumb": {image}})
	voice := publish("3", url.Values{"voice": {audio}})
	withCover := publish("2", url.Values{"href": {video}, "video_thumb": {image}})
	clip := publish("2", url.Values{"href": {video}})
	others := call(other, "Dynamic.setDynamic", url.Values{"type": {"0"}, "title": {"other post"}}, 0)[0]
	if clip["href"] != video || clip["video_thumb"] != "" || withCover["video_thumb"] != image || withCover["href"] != video || pic["thumb"] != image || voice["voice"] != audio {
		t.Fatal("incorrect media in publish response")
	}
	list := func(who member, target string, page string) []map[string]any {
		return call(who, "Dynamic.getHomeDynamic", url.Values{"touid": {target}, "p": {page}}, 0)
	}
	for _, who := range []member{owner, other} {
		rows := list(who, owner.id, "1")
		if len(rows) != 5 {
			t.Fatalf("got %d posts", len(rows))
		}
		for i, want := range []map[string]any{clip, withCover, voice, pic, text} {
			if rows[i]["uid"] != owner.id || rows[i]["id"] != want["id"] || rows[i]["href"] != want["href"] {
				t.Fatal("wrong author, order or playback URL")
			}
		}
	}
	if rows := list(other, other.id, "1"); len(rows) != 1 || rows[0]["id"] != others["id"] {
		t.Fatal("mixed authors in own feed")
	}
	detail := call(owner, "Dynamic.getDynamic", url.Values{"dynamicid": {clip["id"].(string)}}, 0)[0]
	if detail["href"] != video || detail["video_thumb"] != "" {
		t.Fatal("video-only post cannot play from detail")
	}
	exec("UPDATE social_posts SET visibility=3 WHERE id=?", text["id"])
	if len(list(owner, owner.id, "1")) != 5 || len(list(other, owner.id, "1")) != 4 {
		t.Fatal("private post visibility incorrect")
	}
	call(other, "Dynamic.getDynamic", url.Values{"dynamicid": {text["id"].(string)}}, 404)
	call(owner, "Dynamic.del", url.Values{"dynamicid": {pic["id"].(string)}}, 0)
	for i := 0; i < 19; i++ {
		publish("0", url.Values{"title": {"page fixture"}})
	}
	first, second := list(owner, owner.id, "1"), list(owner, owner.id, "2")
	if len(first) != 20 || len(second) != 3 {
		t.Fatalf("page lengths %d and %d", len(first), len(second))
	}
	seen := make(map[any]bool)
	for _, row := range append(first, second...) {
		if seen[row["id"]] || row["id"] == pic["id"] {
			t.Fatal("duplicate or deleted item")
		}
		seen[row["id"]] = true
	}
}
