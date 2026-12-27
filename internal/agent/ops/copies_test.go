package ops

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestFetchGoesOn(t *testing.T) {
	content := strings.Repeat("0123456789", 30000)
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Header.Get("Range"))
		if len(calls) == 1 {
			w.Header().Set("Content-Length", "300000")
			io.WriteString(w, content[:200000])
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
	}))
	defer srv.Close()
	sum := sha256.Sum256([]byte(content))
	d := &download{URL: srv.URL, Size: 300000, SHA256: hex.EncodeToString(sum[:])}
	var out bytes.Buffer
	if err := fetch(t.Context(), d, &out, func(string) {}); err != nil || out.String() != content {
		t.Fatal(err, out.Len())
	}
	if len(calls) != 2 || calls[0] != "" || !strings.HasPrefix(calls[1], "bytes=") || calls[1] == "bytes=0-" {
		t.Error("requests for", calls)
	}
	d.SHA256 = strings.Repeat("0", 64)
	if err := fetch(t.Context(), d, io.Discard, func(string) {}); err == nil || !strings.Contains(err.Error(), "archive_invalid") {
		t.Error("another file was accepted:", err)
	}
}

func TestSendingHasALimit(t *testing.T) {
	var got int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"x"`)
	}))
	defer srv.Close()
	part := func() *io.SectionReader {
		return io.NewSectionReader(strings.NewReader(strings.Repeat("x", 200000)), 0, 200000)
	}
	start := time.Now()
	tag, err := sendPart(t.Context(), srv.URL, part, rate.NewLimiter(125000, copyChunk))
	if err != nil || tag != `"x"` || got != 200000 {
		t.Fatal(tag, err, got)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Error("200 KB at 1 Mbit/s took only", d)
	}
}
