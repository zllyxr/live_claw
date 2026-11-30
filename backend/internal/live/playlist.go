package live

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

func secureStreamURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443")
}

// Only follow playlist references under the same CDN trust policy as the root.
func (s *Service) getMedia(ctx context.Context, u *url.URL, segment bool, provider string) (*http.Response, error) {
	if !secureStreamURL(u) || !(provider == Douyin && isDouyinMediaHost(u.Hostname()) || provider == XVLive && xvMediaHost(u.Hostname()) || provider == Stripchat && stripchatMediaHost(u.Hostname())) {
		return nil, ErrSourceUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Chrome/124.0 Mobile Safari/537.36")
	if provider != Douyin {
		req.Header.Set("Origin", s.origin)
		req.Header.Set("Referer", s.origin+"/")
	} else {
		req.Header.Set("Referer", "https://live.douyin.com/")
	}
	if segment {
		req.Header.Set("Range", "bytes=0-511")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	cors := res.Header.Get("Access-Control-Allow-Origin")
	if res.StatusCode < 200 || res.StatusCode >= 300 || (provider != Douyin && cors != "*" && (s.origin == "" || cors != s.origin)) {
		res.Body.Close()
		return nil, ErrSourceUnavailable
	}
	return res, nil
}

func (s *Service) probePlaylist(ctx context.Context, u *url.URL, depth int, provider string) error {
	res, err := s.getMedia(ctx, u, false, provider)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 || !isHLSManifest(body) {
		return ErrSourceUnavailable
	}
	type rendition struct{ uri, audio string }
	var variants []rendition
	audioGroups := map[string]string{}
	var group, initURI string
	segment := ""
	isVariant := false
	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case provider == Stripchat && (strings.HasPrefix(line, "#EXT-X-KEY:") || strings.HasPrefix(line, "#EXT-X-SESSION-KEY:")) && !strings.HasSuffix(line, ":METHOD=NONE"):
			return ErrSourceUnavailable
		case line == "#EXT-X-ENDLIST":
			return ErrSourceUnavailable
		case strings.HasPrefix(line, "#EXT-X-MAP:") && provider != Douyin:
			initURI = hlsAttr(hlsURI, line)
		case strings.HasPrefix(line, "#EXT-X-MEDIA:") && strings.Contains(line, "TYPE=AUDIO") && provider != Douyin:
			if id := hlsAttr(hlsGroup, line); id != "" {
				audioGroups[id] = hlsAttr(hlsURI, line)
			}
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			group = hlsAttr(variantAudio, line)
			isVariant = true
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case isVariant:
			variants = append(variants, rendition{line, group})
			isVariant = false
		default:
			segment = line
		}
	}
	if len(variants) > 0 && depth < 2 {
		for _, variant := range variants[:min(len(variants), 3)] {
			next, err := res.Request.URL.Parse(variant.uri)
			if err != nil || s.probePlaylist(ctx, next, depth+1, provider) != nil {
				continue
			}
			audio, defined := audioGroups[variant.audio]
			if provider != Douyin && variant.audio != "" && !defined {
				continue
			}
			if audio != "" {
				track, e := res.Request.URL.Parse(audio)
				if e != nil || s.probePlaylist(ctx, track, depth+1, provider) != nil {
					continue
				}
			}
			return nil
		}
		return ErrSourceUnavailable
	}
	if segment == "" {
		return ErrSourceUnavailable
	}
	if initURI != "" {
		init, err := res.Request.URL.Parse(initURI)
		if err != nil || s.probeMedia(ctx, init, provider) != nil {
			return ErrSourceUnavailable
		}
	}
	next, err := res.Request.URL.Parse(segment)
	if err != nil {
		return err
	}
	return s.probeMedia(ctx, next, provider)
}

func (s *Service) probeMedia(ctx context.Context, next *url.URL, provider string) error {
	media, err := s.getMedia(ctx, next, true, provider)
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

func hlsAttr(pattern *regexp.Regexp, line string) string {
	if m := pattern.FindStringSubmatch(line); len(m) > 1 {
		return m[1]
	}
	return ""
}
