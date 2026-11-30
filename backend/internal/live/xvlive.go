package live

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const XVLive = "xvlive"
const Douyin = "douyin"

var xvRoomName = regexp.MustCompile("^[a-z0-9_]{3,64}$")
var dossierAssignment = regexp.MustCompile(`window\.initialRoomDossier\s*=\s*`)
var hlsURI = regexp.MustCompile(`(?:^|[:,])URI="([^"]+)"`)
var hlsGroup = regexp.MustCompile(`(?:^|[:,])GROUP-ID="([^"]+)"`)
var variantAudio = regexp.MustCompile(`(?:^|[:,])AUDIO="([^"]+)"`)

func XVRoom(raw string) (string, string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if !xvRoomName.MatchString(name) {
		return "", "", ErrSourceUnavailable
	}
	return "https://www.xvlivecams.com/" + name + "/", name, nil
}

func xvMediaHost(host string) bool {
	return strings.HasSuffix(strings.ToLower(host), ".live.mmcdn.com")
}

func permittedRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) >= 4 || !secureStreamURL(req.URL) {
		return ErrSourceUnavailable
	}
	from, to := via[0].URL.Hostname(), req.URL.Hostname()
	switch {
	case isDouyinHost(from) && isDouyinHost(to), isDouyinMediaHost(from) && isDouyinMediaHost(to),
		from == "www.xvlivecams.com" && to == from, xvMediaHost(from) && xvMediaHost(to),
		stripchatMediaHost(from) && stripchatMediaHost(to):
		return nil
	}
	return ErrSourceUnavailable
}

func (s *Service) Probe(ctx context.Context, provider, id string) (Source, error) {
	switch provider {
	case Douyin:
		return s.ProbeDouyin(ctx, id)
	case XVLive:
		return s.resolveXVLive(ctx, id)
	default:
		return Source{}, ErrSourceUnavailable
	}
}

func (s *Service) resolveXVLive(ctx context.Context, id string) (Source, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	page, name, err := XVRoom(id)
	if err != nil {
		return Source{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return Source{}, ErrSourceUnavailable
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126 Safari/537.36")
	resp, err := s.client.Do(req)
	if err != nil {
		return Source{}, ErrSourceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Source{}, ErrSourceUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return Source{}, ErrSourceUnavailable
	}
	start := dossierAssignment.FindIndex(body)
	if start == nil {
		return Source{}, ErrSourceUnavailable
	}
	var encoded string
	if json.NewDecoder(bytes.NewReader(body[start[1]:])).Decode(&encoded) != nil {
		return Source{}, ErrSourceUnavailable
	}
	var d struct {
		Username    string          `json:"broadcaster_username"`
		Status      string          `json:"room_status"`
		Password    json.RawMessage `json:"active_password"`
		HasPassword bool            `json:"has_password"`
		HLS         string          `json:"hls_source"`
	}
	if json.Unmarshal([]byte(encoded), &d) != nil || !strings.EqualFold(d.Username, name) || d.Status != "public" || d.HasPassword {
		return Source{}, ErrSourceUnavailable
	}
	switch string(d.Password) {
	case "", "null", "false", `""`:
	default:
		return Source{}, ErrSourceUnavailable
	}
	master, err := url.Parse(d.HLS)
	if err != nil || !strings.HasSuffix(strings.ToLower(master.Path), ".m3u8") || s.probePlaylist(ctx, master, 0, XVLive) != nil {
		return Source{}, ErrSourceUnavailable
	}
	// Preserve the master so native HLS and hls.js can select its associated audio track.
	return Source{URL: master.String(), Format: "hls", Provider: XVLive, RoomID: name, RoomPage: page, CacheSeconds: 30, Delivery: "direct"}, nil
}
