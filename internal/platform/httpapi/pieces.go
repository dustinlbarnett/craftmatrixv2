package httpapi

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pieceStored = "#/components/responses/PieceStored"

	quietPiece  = time.Minute      // without a byte in a piece, then the browser is gone
	nextPiece   = 2 * time.Minute  // without a piece, then the upload is given up
	keepAnswer  = 2 * time.Minute  // for a browser that did not get it
	answerAfter = 25 * time.Second // Cloudflare and others give up on slow answers
)

// Pieces lets a browser send the body of one request in several, because
// proxies often limit the size of a request. The handler runs once, over all
// pieces, and reads one body as usual. Nothing is stored in between.
//
// Every piece has the same URL and Upload-Id. One that was sent before may be
// sent again, so a browser that lost its connection repeats the last one.
type Pieces struct {
	mu  sync.Mutex
	all map[string]*upload
}

type upload struct {
	length int64
	turn   chan struct{} // held by the piece that is received
	at     int64         // bytes the handler has. Only for the holder of turn
	data   chan []byte   // closed after the last byte
	ctx    context.Context
	stop   context.CancelFunc
	idle   *time.Timer
	done   chan struct{} // closed when answer is complete
	answer answer
}

// InPieces reports whether a request is a piece.
func InPieces(r *http.Request) bool { return r.Header.Get("Upload-Id") != "" }

// Serve receives one piece. The first one starts run with a request for the
// whole body. The answer of run is sent as soon as there is one, and until then
// each piece is answered with 202.
func (p *Pieces) Serve(w http.ResponseWriter, r *http.Request, user string, run http.HandlerFunc) {
	if err := p.serve(w, r, user, run); err != nil {
		writeError(w, err)
	}
}

func (p *Pieces) serve(w http.ResponseWriter, r *http.Request, user string, run http.HandlerFunc) *Error {
	id := r.Header.Get("Upload-Id")
	from, err1 := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	length, err2 := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
	if !IsUUID(id) || err1 != nil || err2 != nil || from < 0 || length <= 0 || from > length {
		return Invalid("Upload-Id, Upload-Offset and Upload-Length do not describe a piece of a file")
	}
	if r.ContentLength > length-from {
		return Fail(http.StatusRequestEntityTooLarge, "too_large", "More bytes than announced")
	}
	key := strings.Join([]string{user, r.Method, r.URL.RequestURI(), strconv.FormatInt(length, 10), id}, "\n")
	u := p.find(key, r, from, length, run)
	if u == nil {
		return lost()
	}
	select {
	case u.turn <- struct{}{}:
	case <-r.Context().Done():
		return Invalid("The upload was interrupted")
	}
	u.idle.Stop()
	defer func() {
		if u.at < u.length {
			u.idle.Reset(nextPiece)
		}
		<-u.turn
	}()

	body := NewPatient(&Request{Request: r, W: w}, quietPiece)
	if err := u.receive(r.Context(), body, from); err != nil {
		return err
	}
	io.CopyN(io.Discard, body, 1) // sees the end, which lifts the time limit
	if u.at == u.length {
		select {
		case <-u.done:
		case <-r.Context().Done():
		case <-time.After(answerAfter):
		}
	}
	select {
	case <-u.done:
		// A proxy may only pass on an answer after it got rid of the whole piece.
		io.Copy(io.Discard, io.LimitReader(body, 64<<20))
		maps.Copy(w.Header(), u.answer.header)
		w.WriteHeader(u.answer.status)
		w.Write(u.answer.body.Bytes())
	default:
		w.Header().Set("Upload-Offset", strconv.FormatInt(u.at, 10))
		w.WriteHeader(http.StatusAccepted)
	}
	return nil
}

func lost() *Error {
	return Conflict("offset_mismatch", "The upload was interrupted for too long. Send the file again")
}

// receive passes a piece on to the handler, without what it has already.
func (u *upload) receive(ctx context.Context, body io.Reader, from int64) *Error {
	if from > u.at {
		return lost()
	}
	if _, err := io.CopyN(io.Discard, body, u.at-from); err == io.EOF {
		return nil
	} else if err != nil {
		return Invalid("The upload was interrupted")
	}
	for u.at < u.length {
		b := make([]byte, min(64<<10, u.length-u.at)) // the handler keeps it
		n, err := body.Read(b)
		if n > 0 {
			select {
			case u.data <- b[:n]:
			case <-u.done: // it does not want the rest
				return nil
			case <-ctx.Done():
				return Invalid("The upload was interrupted")
			}
			if u.at += int64(n); u.at == u.length {
				close(u.data)
			}
		}
		if err == io.EOF {
			return nil
		} else if err != nil {
			return Invalid("The upload was interrupted")
		}
	}
	return nil
}

// find returns the upload of a piece. The first piece makes it.
func (p *Pieces) find(key string, r *http.Request, from, length int64, run http.HandlerFunc) *upload {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u := p.all[key]; u != nil || from > 0 {
		return u
	}
	u := &upload{length: length, turn: make(chan struct{}, 1), data: make(chan []byte), done: make(chan struct{}),
		answer: answer{header: http.Header{}}}
	// It outlives the request of the first piece.
	u.ctx, u.stop = context.WithCancel(context.WithoutCancel(r.Context()))
	u.idle = time.AfterFunc(nextPiece, func() {
		p.forget(key, u)
		u.stop()
	})
	if p.all == nil {
		p.all = map[string]*upload{}
	}
	p.all[key] = u

	whole := r.Clone(u.ctx)
	whole.Body, whole.ContentLength = &joined{u: u}, length
	go func() {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "url", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
				u.answer = answer{header: http.Header{}}
				writeError(&u.answer, Fail(500, "internal", "Something went wrong"))
			}
			if u.answer.status == 0 {
				u.answer.status = http.StatusOK
			}
			close(u.done)
			u.stop()
			time.AfterFunc(keepAnswer, func() { p.forget(key, u) })
		}()
		run(&u.answer, whole)
	}()
	return u
}

func (p *Pieces) forget(key string, u *upload) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.all[key] == u {
		delete(p.all, key)
	}
}

// joined is the body that the handler reads.
type joined struct {
	u    *upload
	rest []byte
}

func (j *joined) Read(b []byte) (int, error) {
	if len(j.rest) == 0 {
		select {
		case next, ok := <-j.u.data:
			if !ok {
				return 0, io.EOF
			}
			j.rest = next
		case <-j.u.ctx.Done():
			return 0, j.u.ctx.Err()
		}
	}
	n := copy(b, j.rest)
	j.rest = j.rest[n:]
	return n, nil
}

func (j *joined) Close() error { return nil }

// answer keeps what a handler writes.
type answer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *answer) Header() http.Header { return a.header }

func (a *answer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *answer) Write(b []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	return a.body.Write(b)
}
