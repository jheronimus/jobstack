package headhunter

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	generalURLRegex = regexp.MustCompile(`https?://[^\s"'>)]+`)
)

func isPrivateOrReservedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

func isSafeHost(hostPort string) bool {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = hostPort
	}
	host = strings.TrimSpace(host)
	if host == "" || host == "localhost" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !isPrivateOrReservedIP(ip)
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if isPrivateOrReservedIP(ip) {
			return false
		}
	}
	return true
}

// ResolveAndNormalizeURL checks if rawURL is directly an HH vacancy URL or follows safe HTTP redirects to find one.
func ResolveAndNormalizeURL(ctx context.Context, client *http.Client, rawURL string) (string, string, bool) {
	if clean, vid, ok := NormalizeURL(rawURL); ok {
		return clean, vid, true
	}

	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", "", false
	}

	if !isSafeHost(parsed.Host) {
		return "", "", false
	}

	if client == nil {
		client = &http.Client{
			Timeout: 4 * time.Second,
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		// Try GET fallback in case HEAD is not allowed
		reqGET, errGET := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if errGET != nil {
			return "", "", false
		}
		reqGET.Header.Set("User-Agent", defaultUserAgent)
		resp, err = client.Do(reqGET)
		if err != nil {
			return "", "", false
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.Request != nil && resp.Request.URL != nil {
		finalURL := resp.Request.URL.String()
		return NormalizeURL(finalURL)
	}

	return "", "", false
}

// ExtractAllPotentialHHLinks searches text for direct HH links and shortlinks, returning normalized HH vacancy canonical URLs.
func ExtractAllPotentialHHLinks(ctx context.Context, client *http.Client, text string) []string {
	direct := ExtractHHVacancyLinks(text)
	if len(direct) > 0 {
		return direct
	}

	urls := generalURLRegex.FindAllString(text, -1)
	var results []string
	seen := make(map[string]bool)

	for _, u := range urls {
		if clean, vid, ok := ResolveAndNormalizeURL(ctx, client, u); ok {
			if !seen[vid] {
				seen[vid] = true
				results = append(results, clean)
			}
		}
	}
	return results
}
