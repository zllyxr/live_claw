package live

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"
)

func TestStripchatDirectSourceRequiresPlayableSiteMedia(t *testing.T) {
	const address = "https://station.test/room/master.m3u8"
	t.Setenv("V2_STRIPCHAT_HLS_HOSTS", "station.test")
	for _, tc := range []struct {
		name, url, playlist string
		ok                  bool
	}{
		{"direct feed", address, "#EXTM3U\n#EXTINF:2,\nmedia.ts", true},
		{"untrusted segment", address, "#EXTM3U\n#EXTINF:2,\nhttps://untrusted.test/media.ts", false},
		{"ended", address, "#EXTM3U\n#EXTINF:2,\nmedia.ts\n#EXT-X-ENDLIST", false},
		{"unverified key", address, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:2,\nmedia.ts", false},
		{"untrusted source", "https://other.test/feed.m3u8", "", false},
		{"wrong port", "https://station.test:8080/master.m3u8", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(nil, nil, "https://site.test")
			s.client.Transport = mediaTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "station.test" || r.Header.Get("Origin") != "https://site.test" {
					t.Fatalf("unexpected request to %q", r.URL.Host)
				}
				body := tc.playlist
				if r.URL.Path == "/room/media.ts" {
					body = "\x00\x00\x00\x01video"
				}
				res := mediaReply(r, 200, body)
				res.Header.Set("Access-Control-Allow-Origin", "https://site.test")
				return res, nil
			})
			source, err := s.ProbeStripchat(context.Background(), "sample_room", tc.url)
			if tc.ok != (err == nil) || tc.ok && (source.URL != address || source.Delivery != "direct") {
				t.Fatalf("unexpected probe result %#v %v", source, err)
			}
		})
	}
}

func TestStripchatNamedPlayer(t *testing.T) {
	for _, tc := range []struct {
		name, model, status, teaser, stream string
		online                              bool
	}{
		{"public exact room", "Room_A", "public", "false", "https://cdn.example/live", true},
		{"another model", "Other", "public", "false", "https://cdn.example/live", false},
		{"private", "Room_A", "private", "false", "https://cdn.example/live", false},
		{"teaser", "Room_A", "public", "true", "https://cdn.example/live", false},
		{"missing visibility", "Room_A", "public", "null", "https://cdn.example/live", false},
		{"no stream", "Room_A", "public", "false", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := New(nil, nil, "https://site.test")
			service.client.Transport = mediaTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "go.rmhfrtnd.com" || r.URL.Path != "/api/models" || r.URL.Query().Get("modelsList") != "room_a" || r.URL.Query().Get("strict") != "1" || r.Header.Get("Origin") != "https://site.test" {
					t.Fatal("unexpected source request", r.URL)
				}
				return mediaReply(r, 200, fmt.Sprintf(`{"models":[{"username":%q,"status":%q,"isSfwTeaserInStream":%s,"stream":{"url":%q}}]}`, tc.model, tc.status, tc.teaser, tc.stream)), nil
			})
			src, err := service.ProbeStripchat(context.Background(), "room_a", "")
			if (err == nil) != tc.online {
				t.Fatalf("unexpected availability %v", err)
			}
			if !tc.online {
				return
			}
			u, err := url.Parse(src.URL)
			if err != nil || u.Scheme != "https" || u.Host != "creative.rmhfrtnd.com" || u.Path != "/widgets/Player" || src.Format != "stripchat-player" || src.Delivery != "direct" {
				t.Fatalf("unexpected player %#v", src)
			}
			q := u.Query()
			if q.Get("modelName") != tc.model || q.Get("strict") != "1" {
				t.Fatalf("unexpected broadcaster in %s", u)
			}
			if q.Get("autoplay") != "all" || q.Get("muted") != "1" || q.Get("volumeControl") != "1" {
				t.Fatalf("expected muted autoplay with volume control in %s", u)
			}
		})
	}
}
