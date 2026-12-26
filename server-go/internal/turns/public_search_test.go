package turns

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

type publicRoundTrip func(*http.Request) (*http.Response, error)

func (f publicRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublicSearch(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse("https://html.duckduckgo.com/")
	jar.SetCookies(u, []*http.Cookie{{Name: "private", Value: "local"}})
	calls := 0
	client := &http.Client{Jar: jar, Transport: publicRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != u.Host || r.URL.Path != "/html/" || len(r.Cookies()) != 0 || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected destination or login")
		}
		response := &http.Response{StatusCode: 200, Header: http.Header{}, Request: r}
		switch r.URL.Query().Get("q") {
		case "测试 & +":
			response.Body = io.NopCloser(strings.NewReader(`<html><body><div class="result"><a class="result__a" href="https://example.org/guide">Example guide</a><div class="result__snippet">A snippet</div></div></body></html>`))
		case "redirect":
			response.StatusCode = 302
			response.Header.Set("Location", "https://example.org/never")
			response.Body = http.NoBody
		default:
			t.Fatal("followed result or redirect")
		}
		return response, nil
	})}
	if got, err := PublicSearch(t.Context(), client, "测试 & +"); err != nil || !strings.Contains(got, "Example guide") || !strings.Contains(got, "https://example.org/guide") {
		t.Fatal(got, err)
	}
	for _, q := range []string{"", strings.Repeat("x", 301), "redirect"} {
		if _, err := PublicSearch(t.Context(), client, q); err == nil {
			t.Error("unexpected success")
		}
	}
	if calls != 2 || client.Jar != jar || client.CheckRedirect != nil {
		t.Fatal("visited results or changed shared client")
	}
}
