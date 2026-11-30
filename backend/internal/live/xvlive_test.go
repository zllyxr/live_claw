package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestXVLivePublicRoomPlayback(t *testing.T) {
	const master = "https://edge1.live.mmcdn.com/hls/master.m3u8"
	for _, tc := range []struct {
		name, status, user, password, url string
		audioFails, missingCORS, ok       bool
	}{
		{"separate audio", "public", "HoneyBurr", "", master, false, false, true},
		{"offline", "offline", "HoneyBurr", "", master, false, false, false},
		{"private", "private", "HoneyBurr", "", master, false, false, false},
		{"password protected", "public", "HoneyBurr", "yes", master, false, false, false},
		{"wrong room", "public", "different", "", master, false, false, false},
		{"untrusted CDN", "public", "HoneyBurr", "", "https://cdn.example/test.m3u8", false, false, false},
		{"audio unavailable", "public", "HoneyBurr", "", master, true, false, false},
		{"no browser CORS", "public", "HoneyBurr", "", master, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(nil, nil, "https://example.test")
			got := map[string]bool{}
			s.client.Transport = mediaTransport(func(req *http.Request) (*http.Response, error) {
				got[req.URL.Path] = true
				if req.URL.Host == "www.xvlivecams.com" {
					if req.URL.Path != "/honeyburr/" {
						t.Fatal("wrong canonical URL")
					}
					dossier, _ := json.Marshal(map[string]string{"room_status": tc.status, "broadcaster_username": tc.user, "active_password": tc.password, "hls_source": tc.url})
					wrapped, _ := json.Marshal(string(dossier))
					return mediaReply(req, 200, "window.initialRoomDossier = "+string(wrapped)+";"), nil
				}
				if req.URL.Host != "edge1.live.mmcdn.com" {
					t.Fatalf("unexpected host")
				}
				if req.Header.Get("Origin") != "https://example.test" || req.Header.Get("Cookie") != "" {
					t.Fatal("unexpected cross-site request")
				}
				code, body := 200, ""
				switch req.URL.Path {
				case "/hls/master.m3u8":
					body = "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",URI=\"audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=500000,AUDIO=\"a\"\nvideo.m3u8"
				case "/hls/audio.m3u8":
					body = "#EXTM3U\n#EXTINF:2,\naudio.m4s"
				case "/hls/video.m3u8":
					body = "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2,\nvideo.m4s"
				case "/hls/init.mp4", "/hls/video.m4s", "/hls/audio.m4s":
					body = "\x00\x00\x01\x80ftyp"
				default:
					t.Fatalf("unexpected media path")
				}
				if tc.audioFails && req.URL.Path == "/hls/audio.m4s" {
					code = 404
				}
				resp := mediaReply(req, code, body)
				if !tc.missingCORS {
					resp.Header.Set("Access-Control-Allow-Origin", "*")
				}
				return resp, nil
			})
			src, err := s.Probe(context.Background(), XVLive, "HoneyBurr")
			if tc.ok {
				if err != nil || src.URL != master || src.Provider != XVLive || src.RoomID != "honeyburr" || !got["/hls/init.mp4"] || !got["/hls/video.m4s"] || !got["/hls/audio.m4s"] {
					t.Fatalf("missing playback evidence %v %v", err, got)
				}
			} else if !errors.Is(err, ErrSourceUnavailable) {
				t.Fatalf("expected unavailable, got %v", err)
			}
		})
	}
}

func TestXVLiveRejectsInvalidRoomAndCrossProviderRedirect(t *testing.T) {
	for _, id := range []string{"", "../wrong", "a/b", "https://example.test/name/", strings.Repeat("a", 65)} {
		if _, _, e := XVRoom(id); e == nil {
			t.Fatalf("invalid room accepted")
		}
	}
	req := func(raw string) *http.Request { u, _ := url.Parse(raw); return &http.Request{URL: u} }
	first := []*http.Request{req("https://edge1.live.mmcdn.com/a.m3u8")}
	for _, v := range []string{"https://live.douyin.com/", "http://edge2.live.mmcdn.com/a", "https://example.test/", "https://edge.live.mmcdn.com:9999/test"} {
		if permittedRedirect(req(v), first) == nil {
			t.Fatal("redirect accepted")
		}
	}
}
