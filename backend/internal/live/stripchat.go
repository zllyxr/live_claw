package live

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const Stripchat = "stripchat"

// Operators can explicitly trust an additional origin for a station-supplied feed.
// Every rendition, segment and redirect must stay on an approved HTTPS media host.
func stripchatMediaHost(host string) bool {
	host = strings.ToLower(host)
	for _, suffix := range []string{".stripcdn.com", ".doppiocdn.com", ".doppiocdn.org", ".doppiocdn.live"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	for _, allowed := range strings.Split(os.Getenv("V2_STRIPCHAT_HLS_HOSTS"), ",") {
		if host != "" && strings.EqualFold(host, strings.TrimSpace(allowed)) {
			return true
		}
	}
	return false
}

func (s *Service) ProbeStripchat(ctx context.Context, roomID, address string) (Source, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if address == "" {
		return s.stripchatPlayer(ctx, roomID)
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > 4096 || !secureStreamURL(u) || u.Fragment != "" || !stripchatMediaHost(u.Hostname()) || !strings.HasSuffix(strings.ToLower(u.Path), ".m3u8") {
		return Source{}, ErrSourceUnavailable
	}
	if err := s.probePlaylist(ctx, u, 0, Stripchat); err != nil {
		return Source{}, ErrSourceUnavailable
	}
	return Source{Provider: Stripchat, RoomID: roomID, RoomPage: "https://zh.stripchat.com/" + roomID,
		URL: u.String(), Format: "hls", CacheSeconds: 30, Delivery: "direct"}, nil
}

// The provider player performs the viewer-specific availability and media requests.
// Check the exact broadcaster before returning the player, including on health rechecks.
func (s *Service) stripchatPlayer(ctx context.Context, roomID string) (Source, error) {
	if !douyinRoomIDPattern.MatchString(roomID) {
		return Source{}, ErrSourceUnavailable
	}
	query := url.Values{"modelsList": {roomID}, "strict": {"1"}, "limit": {"1"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://go.rmhfrtnd.com/api/models?"+query.Encode(), nil)
	if err != nil {
		return Source{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", s.origin)
	req.Header.Set("Referer", s.origin+"/")
	resp, err := s.client.Do(req)
	if err != nil {
		return Source{}, ErrSourceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Source{}, ErrSourceUnavailable
	}
	var data struct {
		Models []struct {
			Username            string
			Status              string
			IsSfwTeaserInStream *bool
			Stream              struct{ URL string }
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&data); err != nil || len(data.Models) != 1 {
		return Source{}, ErrSourceUnavailable
	}
	m := data.Models[0]
	if !strings.EqualFold(m.Username, roomID) || m.Status != "public" || m.IsSfwTeaserInStream == nil || *m.IsSfwTeaserInStream || m.Stream.URL == "" {
		return Source{}, ErrSourceUnavailable
	}
	player := url.URL{Scheme: "https", Host: "creative.rmhfrtnd.com", Path: "/widgets/Player"}
	player.RawQuery = url.Values{"modelName": {m.Username}, "strict": {"1"}, "autoplay": {"playButton"}, "muted": {"1"}, "volumeControl": {"1"}}.Encode()
	return Source{Provider: Stripchat, RoomID: m.Username, RoomPage: "https://zh.stripchat.com/" + m.Username,
		URL: player.String(), Format: "stripchat-player", Delivery: "direct", CacheSeconds: 30}, nil
}
