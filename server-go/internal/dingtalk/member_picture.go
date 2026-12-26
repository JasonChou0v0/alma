package dingtalk

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const maxMemberPicture = 5 << 20

var errMemberPicture = errors.New("member picture unavailable")

func memberCDN(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range []string{"dingtalk.com", "alicdn.com", "aliyuncs.com", "dingding.xin"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// Use only the robot-issued URL for this message. No files, cookies,
// arbitrary user URLs or signed media links go to the model.
func (a *API) memberPicture(ctx context.Context, code string, current func() bool) ([]byte, string, error) {
	endpoint, err := a.downloadURL(ctx, code)
	if err != nil || !current() {
		return nil, "", errMemberPicture
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil || !memberCDN(req.URL) {
		return nil, "", errMemberPicture
	}
	client := *a.http()
	client.Jar = nil
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 2 || !memberCDN(req.URL) || !current() {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", errMemberPicture
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxMemberPicture {
		return nil, "", errMemberPicture
	}
	return memberImageData(resp.Body)
}

func memberImageData(r io.Reader) ([]byte, string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMemberPicture+1))
	if err != nil || len(data) > maxMemberPicture {
		return nil, "", errMemberPicture
	}
	dim, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || dim.Width <= 0 || dim.Height <= 0 || dim.Width > 8192 || dim.Height > 8192 || dim.Width*dim.Height > 16000000 {
		return nil, "", errMemberPicture
	}
	return data, "image/" + format, nil
}
