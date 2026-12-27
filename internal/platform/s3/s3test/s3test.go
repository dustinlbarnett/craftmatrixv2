// Package s3test is a small S3 server for tests. It checks signatures, and
// keeps old versions like a bucket at Backblaze.
package s3test

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"craftmatrix/internal/platform/s3"
)

type object struct{ version, content string }

type upload struct {
	key   string
	parts map[int]string
}

// Server has one bucket.
type Server struct {
	Bucket s3.Bucket

	mu      sync.Mutex
	next    int
	objects map[string][]object // newest last
	uploads map[string]*upload
	fail    func(r *http.Request) int
}

// Start runs a server until the test ends.
func Start(t testing.TB) *Server {
	s := &Server{objects: map[string][]object{}, uploads: map[string]*upload{}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.Bucket = s3.Bucket{Endpoint: srv.URL, Region: "test-1", Name: "worlds", AccessKey: "key", SecretKey: "secret"}
	return s
}

// Fail lets f choose requests that are answered with an error status. It
// returns 0 for all others.
func (s *Server) Fail(f func(r *http.Request) int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = f
}

// Objects returns the content of every object, with old versions, by key.
func (s *Server) Objects() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]string{}
	for k, list := range s.objects {
		for _, o := range list {
			out[k] = append(out[k], o.content)
		}
	}
	return out
}

// Uploads counts those that are neither finished nor dropped.
func (s *Server) Uploads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploads)
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code><Message>The test server says %s.</Message></Error>", code, code)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		if status := s.fail(r); status != 0 {
			refuse(w, status, "TestFailure")
			return
		}
	}
	if !s.Bucket.Signed(r) {
		refuse(w, 403, "SignatureDoesNotMatch")
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/"+s.Bucket.Name+"/")
	if !ok {
		refuse(w, 404, "NoSuchBucket")
		return
	}
	q := r.URL.Query()
	up := s.uploads[q.Get("uploadId")]
	if q.Has("uploadId") && (up == nil || up.key != key) {
		refuse(w, 404, "NoSuchUpload")
		return
	}
	s.next++
	switch {
	case r.Method == "POST" && q.Has("uploads"):
		id := fmt.Sprint("upload/", s.next)
		s.uploads[id] = &upload{key, map[int]string{}}
		fmt.Fprintf(w, "<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>", id)
	case r.Method == "PUT" && up != nil:
		n, _ := strconv.Atoi(q.Get("partNumber"))
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		up.parts[n] = string(b)
		w.Header().Set("ETag", tag(string(b)))
	case r.Method == "POST" && up != nil:
		var in struct {
			Part []struct {
				PartNumber int
				ETag       string
			}
		}
		b, _ := io.ReadAll(r.Body)
		if err := xml.Unmarshal(b, &in); err != nil || len(in.Part) != len(up.parts) {
			refuse(w, 400, "InvalidPart")
			return
		}
		all := ""
		for i, n := range slices.Sorted(maps.Keys(up.parts)) {
			if in.Part[i].PartNumber != n || in.Part[i].ETag != tag(up.parts[n]) {
				refuse(w, 400, "InvalidPart")
				return
			}
			all += up.parts[n]
		}
		delete(s.uploads, q.Get("uploadId"))
		s.objects[key] = append(s.objects[key], object{fmt.Sprint("v", s.next), all})
		fmt.Fprint(w, "<CompleteMultipartUploadResult></CompleteMultipartUploadResult>")
	case r.Method == "DELETE" && up != nil:
		delete(s.uploads, q.Get("uploadId"))
		w.WriteHeader(204)
	case r.Method == "DELETE":
		// Without a version, a real bucket would only hide the object.
		s.objects[key] = slices.DeleteFunc(s.objects[key], func(o object) bool { return o.version == q.Get("versionId") })
		if len(s.objects[key]) == 0 {
			delete(s.objects, key)
		}
		w.WriteHeader(204)
	case r.Method == "GET" || r.Method == "HEAD":
		list := s.objects[key]
		at := len(list) - 1
		if v := q.Get("versionId"); v != "" {
			at = slices.IndexFunc(list, func(o object) bool { return o.version == v })
		}
		if at < 0 {
			refuse(w, 404, "NoSuchKey")
			return
		}
		body, status, from := list[at].content, 200, 0
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &from); err == nil {
			body, status = body[from:], 206
		}
		w.Header().Set("X-Amz-Version-Id", list[at].version)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(status)
		io.WriteString(w, body)
	default:
		refuse(w, 405, "MethodNotAllowed")
	}
}

func tag(content string) string {
	sum := md5.Sum([]byte(content))
	return `"` + hex.EncodeToString(sum[:]) + `"`
}
