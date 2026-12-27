package s3_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"craftmatrix/internal/platform/s3"
	"craftmatrix/internal/platform/s3/s3test"
)

func TestBucket(t *testing.T) {
	srv, ctx := s3test.Start(t), t.Context()
	b, key := srv.Bucket, "a folder/ü+=&.tar.gz"
	if err := b.Check(ctx, key); err != nil {
		t.Fatal(err)
	}
	if len(srv.Objects()) != 0 || srv.Uploads() != 0 {
		t.Error("the check left something behind:", srv.Objects(), srv.Uploads())
	}

	// Two versions, of which only the first goes.
	put := func(parts ...string) s3.Object {
		t.Helper()
		id, err := b.Begin(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		var tags []string
		for i, link := range b.PartLinks(key, id, len(parts), time.Hour) {
			res, err := s3.Send(ctx, "PUT", link, strings.NewReader(parts[i]), int64(len(parts[i])))
			if err != nil {
				t.Fatal(err)
			}
			tags = append(tags, res.Header.Get("ETag"))
		}
		size := int64(len(strings.Join(parts, "")))
		if _, err := b.Finish(ctx, key, id, tags, size+1); !s3.Refused(err) {
			t.Error("a file of the wrong size:", err)
		}
		o, err := b.Finish(ctx, key, id, tags, size) // the answer to the first call was lost
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	first, second := put("hello ", "world"), put("new")
	body, err := s3.Fetch(ctx, b.GetLink(first, time.Hour), 6)
	if err != nil {
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(body); string(rest) != "world" {
		t.Errorf("the rest is %q", rest)
	}
	for range 2 {
		if err := b.Delete(ctx, first); err != nil {
			t.Fatal(err)
		}
	}
	if o, size, err := b.Look(ctx, key); err != nil || o != second || size != 3 {
		t.Error(o, size, err)
	}

	// What goes wrong is explained without the link.
	wrong := b
	wrong.SecretKey = "other"
	gone := b
	gone.Endpoint = "http://127.0.0.1:1"
	for _, x := range []struct {
		b    s3.Bucket
		want string
	}{{wrong, "SignatureDoesNotMatch"}, {gone, "cannot be reached"}} {
		if err := x.b.Check(ctx, key); err == nil || !strings.Contains(err.Error(), x.want) || strings.Contains(err.Error(), "X-Amz") {
			t.Error(err)
		}
	}
	srv.Fail(func(r *http.Request) int { return 503 })
	if _, err := b.Begin(ctx, key); err == nil || s3.Refused(err) {
		t.Error("a storage that is down:", err)
	}
}
