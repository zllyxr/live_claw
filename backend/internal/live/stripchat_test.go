package live

import (
	"context"
	"net/http"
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
