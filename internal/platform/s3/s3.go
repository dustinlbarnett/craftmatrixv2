// Package s3 talks to object storage that speaks the S3 protocol: Amazon S3,
// Backblaze B2, Cloudflare R2, Wasabi, DigitalOcean Spaces, MinIO and others.
//
// Every request is a presigned link. A host can therefore send or fetch one
// object without ever seeing the keys of the bucket.
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Bucket is a place for objects, and the keys to it.
type Bucket struct {
	Endpoint  string // such as https://s3.eu-central-1.amazonaws.com, without a path
	Region    string
	Name      string
	AccessKey string
	SecretKey string
}

// Object names one version of an object. Version is empty in a bucket that
// keeps only one.
type Object struct {
	Key     string
	Version string
}

// Error is an answer that refuses a request.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	switch {
	case e.Code == "":
		return "the storage answered with " + strconv.Itoa(e.Status)
	case e.Message == "":
		return "the storage refused with " + e.Code
	}
	return "the storage refused with " + e.Code + ": " + strings.TrimSuffix(e.Message, ".")
}

// Refused reports whether the storage said no, and would say so again.
func Refused(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status < 500 && e.Status != http.StatusRequestTimeout && e.Status != http.StatusTooManyRequests
}

// IsMissing reports whether what was asked for does not exist.
func IsMissing(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// escape encodes everything but unreserved characters, as the signature needs.
func escape(s string, slash bool) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 || c == '/' && slash {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func mac(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

// Link returns a link that allows one request until it expires, which is in 7
// days at most. It is itself a secret.
func (b Bucket) Link(method, key string, query map[string]string, valid time.Duration) string {
	return b.link(method, key, query, valid, time.Now())
}

// link signs with version 4 of the AWS signature, in the query.
func (b Bucket) link(method, key string, query map[string]string, valid time.Duration, now time.Time) string {
	_, host, _ := strings.Cut(b.Endpoint, "://")
	path := "/" + escape(b.Name, false)
	if key != "" {
		path += "/" + escape(key, true)
	}
	stamp := now.UTC().Format("20060102T150405Z")
	scope := stamp[:8] + "/" + b.Region + "/s3/aws4_request"
	all := map[string]string{
		"X-Amz-Algorithm": "AWS4-HMAC-SHA256", "X-Amz-Credential": b.AccessKey + "/" + scope, "X-Amz-Date": stamp,
		"X-Amz-Expires": strconv.Itoa(int(valid.Seconds())), "X-Amz-SignedHeaders": "host",
	}
	for k, v := range query {
		all[k] = v
	}
	pairs := make([]string, 0, len(all))
	for k, v := range all {
		pairs = append(pairs, escape(k, false)+"="+escape(v, false))
	}
	slices.Sort(pairs)
	signed := strings.Join(pairs, "&")

	request := sha256.Sum256([]byte(strings.Join([]string{method, path, signed, "host:" + host + "\n", "host", "UNSIGNED-PAYLOAD"}, "\n")))
	signing := []byte("AWS4" + b.SecretKey)
	for _, part := range []string{stamp[:8], b.Region, "s3", "aws4_request"} {
		signing = mac(signing, part)
	}
	signature := mac(signing, "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+hex.EncodeToString(request[:]))
	return b.Endpoint + path + "?" + signed + "&X-Amz-Signature=" + hex.EncodeToString(signature)
}

// Signed reports whether a request came through a link of this bucket that is
// still valid. Test servers use it.
func (b Bucket) Signed(r *http.Request) bool {
	q := r.URL.Query()
	at, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	seconds, err2 := strconv.Atoi(q.Get("X-Amz-Expires"))
	valid := time.Duration(seconds) * time.Second
	if err != nil || err2 != nil || time.Since(at) > valid {
		return false
	}
	rest := map[string]string{}
	for k := range q {
		if !strings.HasPrefix(k, "X-Amz-") {
			rest[k] = q.Get(k)
		}
	}
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"+b.Name), "/")
	return strings.HasSuffix(b.link(r.Method, key, rest, valid, at), r.URL.EscapedPath()+"?"+r.URL.RawQuery)
}

// client follows no redirect: the signature is only good for one address.
var client = &http.Client{
	Transport:     transport(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 2 * time.Minute // completing a large upload takes a while
	return t
}

// Send uses a link. Errors do not contain it. A caller that gets no error must
// close the body.
func Send(ctx context.Context, method, link string, body io.Reader, size int64) (*http.Response, error) {
	return send(ctx, method, link, body, size, "")
}

// Fetch opens a link for GET at an offset, to go on after an interruption.
func Fetch(ctx context.Context, link string, from int64) (io.ReadCloser, error) {
	part := ""
	if from > 0 {
		part = fmt.Sprintf("bytes=%d-", from)
	}
	res, err := send(ctx, "GET", link, nil, 0, part)
	if err != nil {
		return nil, err
	}
	if from > 0 && res.StatusCode != http.StatusPartialContent {
		if _, err := io.CopyN(io.Discard, res.Body, from); err != nil {
			res.Body.Close()
			return nil, err
		}
	}
	return res.Body, nil
}

func send(ctx context.Context, method, link string, body io.Reader, size int64, part string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, link, body)
	if err != nil {
		return nil, errors.New("the address of the storage is not valid")
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	if part != "" {
		req.Header.Set("Range", part)
	}
	res, err := client.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err // without the link
		}
		return nil, fmt.Errorf("the storage cannot be reached: %w", err)
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		return nil, refusal(res)
	}
	return res, nil
}

func refusal(res *http.Response) error {
	e := &Error{Status: res.StatusCode}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var in struct {
		Code    string
		Message string
	}
	if xml.Unmarshal(b, &in) == nil {
		e.Code, e.Message = in.Code, in.Message
	}
	if e.Code == "" && res.StatusCode/100 == 3 {
		e.Code, e.Message = "Redirect", "The bucket is in another region or at another address"
	}
	return e
}

// call sends a small request and returns the start of the answer.
func (b Bucket) call(ctx context.Context, method, key string, query map[string]string, body []byte) (http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := Send(ctx, method, b.Link(method, key, query, 15*time.Minute), bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.Header, out, err
}

// Begin starts an upload in parts and returns its id.
func (b Bucket) Begin(ctx context.Context, key string) (string, error) {
	_, out, err := b.call(ctx, "POST", key, map[string]string{"uploads": ""}, nil)
	if err != nil {
		return "", err
	}
	var in struct {
		ID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(out, &in); err != nil || in.ID == "" {
		return "", errors.New("the storage did not answer like S3 does")
	}
	return in.ID, nil
}

// PartLinks returns the links for the parts of an upload, in order.
func (b Bucket) PartLinks(key, upload string, parts int, valid time.Duration) []string {
	out := make([]string, parts)
	for i := range out {
		out[i] = b.Link("PUT", key, map[string]string{"partNumber": strconv.Itoa(i + 1), "uploadId": upload}, valid)
	}
	return out
}

// Finish turns the parts into the object. The tags are what the storage said
// about each part. If an earlier call worked without us knowing, the object is
// there, and that is no error.
func (b Bucket) Finish(ctx context.Context, key, upload string, tags []string, size int64) (Object, error) {
	type part struct {
		PartNumber int
		ETag       string
	}
	list := struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Part    []part
	}{}
	for i, t := range tags {
		list.Part = append(list.Part, part{i + 1, t})
	}
	body, err := xml.Marshal(list)
	if err != nil {
		return Object{}, err
	}
	_, out, err := b.call(ctx, "POST", key, map[string]string{"uploadId": upload}, body)
	if err == nil {
		// Amazon says 200 before it starts, and can still fail afterwards.
		var in struct {
			XMLName xml.Name
			Code    string
			Message string
		}
		if xml.Unmarshal(out, &in) == nil && in.XMLName.Local == "Error" {
			err = &Error{Status: 500, Code: in.Code, Message: in.Message}
		}
	}
	if err != nil && !IsMissing(err) {
		return Object{}, err
	}
	o, there, e := b.Look(ctx, key)
	switch {
	case err != nil && e != nil:
		return Object{}, err
	case e != nil:
		return Object{}, e
	case there != size:
		return Object{}, &Error{Status: 409, Code: "WrongSize", Message: fmt.Sprintf("%d bytes arrived of %d", there, size)}
	}
	return o, nil
}

// Look returns the newest version of an object and its size.
func (b Bucket) Look(ctx context.Context, key string) (Object, int64, error) {
	h, _, err := b.call(ctx, "HEAD", key, nil, nil)
	if err != nil {
		return Object{}, 0, err
	}
	size, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	return Object{Key: key, Version: version(h)}, size, err
}

func version(h http.Header) string {
	if v := h.Get("X-Amz-Version-Id"); v != "null" {
		return v
	}
	return ""
}

// Abort drops the parts of an upload that was not finished. They cost money,
// but no list of objects shows them.
func (b Bucket) Abort(ctx context.Context, key, upload string) error {
	_, _, err := b.call(ctx, "DELETE", key, map[string]string{"uploadId": upload}, nil)
	if IsMissing(err) {
		return nil
	}
	return err
}

// Delete removes an object for good. Without the version, a bucket that keeps
// old versions would only hide it. Backblaze's buckets do by default.
func (b Bucket) Delete(ctx context.Context, o Object) error {
	query := map[string]string{}
	if o.Version != "" {
		query["versionId"] = o.Version
	}
	_, _, err := b.call(ctx, "DELETE", o.Key, query, nil)
	if IsMissing(err) {
		return nil
	}
	return err
}

// Get opens an object.
func (b Bucket) Get(ctx context.Context, o Object) (*http.Response, error) {
	return Send(ctx, "GET", b.GetLink(o, 15*time.Minute), nil, 0)
}

func (b Bucket) GetLink(o Object, valid time.Duration) string {
	query := map[string]string{}
	if o.Version != "" {
		query["versionId"] = o.Version
	}
	return b.Link("GET", o.Key, query, valid)
}

// Check tries everything that backups need, with a small object that is gone
// again afterwards.
func (b Bucket) Check(ctx context.Context, key string) error {
	const text = "CraftMatrix checks that it can store backups here."
	upload, err := b.Begin(ctx, key)
	if err != nil {
		return fmt.Errorf("starting an upload: %w", err)
	}
	res, err := Send(ctx, "PUT", b.PartLinks(key, upload, 1, 15*time.Minute)[0], strings.NewReader(text), int64(len(text)))
	if err != nil {
		return errors.Join(fmt.Errorf("sending a file: %w", err), b.Abort(ctx, key, upload))
	}
	res.Body.Close()
	o, err := b.Finish(ctx, key, upload, []string{res.Header.Get("ETag")}, int64(len(text)))
	if err != nil {
		return errors.Join(fmt.Errorf("finishing an upload: %w", err), b.Abort(ctx, key, upload))
	}
	got, err := b.Get(ctx, o)
	if err == nil {
		var back []byte
		back, err = io.ReadAll(io.LimitReader(got.Body, 1<<10))
		got.Body.Close()
		if err == nil && string(back) != text {
			err = errors.New("the storage returned something else than was sent")
		}
	}
	if err != nil {
		return errors.Join(fmt.Errorf("reading a file: %w", err), b.Delete(ctx, o))
	}
	if err := b.Delete(ctx, o); err != nil {
		return fmt.Errorf("deleting a file: %w", err)
	}
	return nil
}
