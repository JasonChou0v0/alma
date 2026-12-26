package turns

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/htmlmd"
)

// PublicSearch reuses the native search results parser for explicitly
// authorized queries. No browser, cookies, MCP, result visits or Node fallback.
func PublicSearch(ctx context.Context, client *http.Client, query string) (string, error) {
	unavailable := errors.New("public search unavailable")
	if client == nil || strings.TrimSpace(query) == "" || len([]rune(query)) > 300 {
		return "", unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := *client
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	endpoint := serpURL("DuckDuckGo", query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", unavailable
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Alma/1.0)")
	resp, err := c.Do(req)
	if err != nil {
		return "", unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", unavailable
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, webSearchMaxBody+1))
	if err != nil || len(data) > webSearchMaxBody {
		return "", unavailable
	}
	raw, ok := duckDuckGoSerp(&domDoc{root: htmlmd.Parse(string(data)), address: endpoint})
	if !ok {
		return "", unavailable
	}
	hits, ok := sanitizeSerpResults(raw)
	if !ok {
		return "", unavailable
	}
	var lines []string
	for _, r := range hits {
		u, e := url.Parse(r.url)
		if e != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" || len(r.url) > 900 || len(r.title) > 500 {
			continue
		}
		lines = append(lines, strings.Join(strings.Fields(r.title), " ")+"\n"+r.url)
		if len(lines) == 5 {
			break
		}
	}
	if len(lines) == 0 {
		return "", unavailable
	}
	return strings.Join(lines, "\n\n"), nil
}
