package server

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

func TestDingtalkVisionWire(t *testing.T) {
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		data, _ := io.ReadAll(r.Body)
		body := string(data)
		if strings.Contains(body, `"tools"`) || strings.Contains(body, "downloadCode") || !strings.Contains(body, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(pic.Bytes())) || !strings.Contains(body, "describe") {
			t.Error("wrong vision payload")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"v1","object":"chat.completion","created":1,"model":"vision","choices":[{"index":0,"message":{"role":"assistant","content":"described"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	db, _ := openBotsServerTestDB(t)
	if _, err := db.Exec(`INSERT INTO providers (id,name,type,models,available_models,api_key,base_url,enabled,created_at,updated_at) VALUES ('local-test','Local test','custom','[]','[]','fixture',?,1,'c','u')`, srv.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	getDB := func() *sql.DB { return db }
	call := dingtalkVision(&toolgen.Service{DB: getDB, Net: &providers.Streamer{DB: getDB}})
	if got, err := call(t.Context(), "local-test:vision", "describe", pic.Bytes(), "image/png"); err != nil || got != "described" {
		t.Fatal(got, err)
	}
	if _, err := call(t.Context(), "acp:local", "describe", pic.Bytes(), "image/png"); err == nil {
		t.Error("ACP accepted")
	}
	if _, err := call(t.Context(), "local-test:vision", "describe", pic.Bytes(), "image/svg+xml"); err == nil || calls.Load() != 1 {
		t.Fatal("invalid image reached provider")
	}
}
