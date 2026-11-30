package live

import (
	"context"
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
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > 4096 || !secureStreamURL(u) || u.Fragment != "" || !stripchatMediaHost(u.Hostname()) || !strings.HasSuffix(strings.ToLower(u.Path), ".m3u8") {
		return Source{}, ErrSourceUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.probePlaylist(ctx, u, 0, Stripchat); err != nil {
		return Source{}, ErrSourceUnavailable
	}
	return Source{Provider: Stripchat, RoomID: roomID, RoomPage: "https://zh.stripchat.com/" + roomID,
		URL: u.String(), Format: "hls", CacheSeconds: 30, Delivery: "direct"}, nil
}
