package live

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func secureStreamURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443")
}

// Only follow playlist references under the same CDN trust policy as the root.
func (s *Service) getMedia(ctx context.Context, u *url.URL, segment bool) (*http.Response, error) {
	if !secureStreamURL(u) || !isDouyinMediaHost(u.Hostname()) {
		return nil, ErrSourceUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Chrome/124.0 Mobile Safari/537.36")
	req.Header.Set("Referer", "https://live.douyin.com/")
	if segment {
		req.Header.Set("Range", "bytes=0-511")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, ErrSourceUnavailable
	}
	return res, nil
}

func (s *Service) probePlaylist(ctx context.Context, u *url.URL, depth int) error {
	res, err := s.getMedia(ctx, u, false)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || !isHLSManifest(body) {
		return ErrSourceUnavailable
	}
	var variants []string
	segment := ""
	isVariant := false
	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "#EXT-X-ENDLIST":
			return ErrSourceUnavailable
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			isVariant = true
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case isVariant:
			variants = append(variants, line)
			isVariant = false
		default:
			segment = line
		}
	}
	if len(variants) > 0 && depth < 2 {
		for _, variant := range variants[:min(len(variants), 3)] {
			next, err := res.Request.URL.Parse(variant)
			if err == nil && s.probePlaylist(ctx, next, depth+1) == nil {
				return nil
			}
		}
		return ErrSourceUnavailable
	}
	if segment == "" {
		return ErrSourceUnavailable
	}
	next, err := res.Request.URL.Parse(segment)
	if err != nil {
		return err
	}
	media, err := s.getMedia(ctx, next, true)
	if err != nil {
		return err
	}
	defer media.Body.Close()
	data, err := io.ReadAll(io.LimitReader(media.Body, 512))
	contentType := strings.ToLower(media.Header.Get("Content-Type"))
	if err != nil || len(data) == 0 || strings.Contains(contentType, "html") || strings.Contains(contentType, "xml") || strings.Contains(contentType, "json") || strings.HasPrefix(http.DetectContentType(data), "text/") {
		return ErrSourceUnavailable
	}
	return nil
}
