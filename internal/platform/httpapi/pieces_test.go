package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

const pieceID = "00000000-0000-4000-8000-000000000001"

type sender struct {
	p      Pieces
	runs   int
	length int
	run    http.HandlerFunc
}

func (s *sender) as(user string, from int, body io.Reader) (int, string) {
	r := httptest.NewRequest("POST", "/addon-files?file_name=a", body)
	r.Header.Set("Upload-Id", pieceID)
	r.Header.Set("Upload-Offset", fmt.Sprint(from))
	r.Header.Set("Upload-Length", fmt.Sprint(s.length))
	w := httptest.NewRecorder()
	s.p.Serve(w, r, user, func(w http.ResponseWriter, r *http.Request) { s.runs++; s.run(w, r) })
	return w.Code, w.Body.String()
}

func (s *sender) send(t *testing.T, from int, body io.Reader, status int, want string) {
	t.Helper()
	if code, got := s.as("ann", from, body); code != status || !strings.Contains(got, want) {
		t.Errorf("piece at %d: got %d %q, want %d %q", from, code, got, status, want)
	}
}

func echo(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, Invalid(err.Error()))
		return
	}
	w.Header().Set("X-Length", fmt.Sprint(r.ContentLength))
	w.WriteHeader(201)
	w.Write(b)
}

func TestPieces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &sender{length: 10, run: echo}
		text := strings.NewReader
		s.send(t, 0, text("0123"), 202, "")
		s.send(t, 0, text("0123"), 202, "") // the answer was lost
		// The connection was lost within a piece, and then it is sent again.
		s.send(t, 4, io.MultiReader(text("45"), iotest.ErrReader(io.ErrUnexpectedEOF)), 400, "interrupted")
		if code, _ := s.as("bob", 4, text("xxxx")); code != 409 {
			t.Errorf("a piece from someone else: got %d", code)
		}
		s.send(t, 8, text("89"), 409, "offset_mismatch")
		time.Sleep(nextPiece - time.Second)
		s.send(t, 4, text("4567"), 202, "")
		s.send(t, 8, text("89"), 201, "0123456789")
		s.send(t, 8, text("89"), 201, "0123456789")
		if s.runs != 1 {
			t.Errorf("the handler ran %d times", s.runs)
		}
		time.Sleep(keepAnswer + time.Second)
		s.p.mu.Lock()
		defer s.p.mu.Unlock()
		if len(s.p.all) != 0 {
			t.Error("the answer is kept forever")
		}
	})
}

func TestLargePieces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := bytes.Repeat([]byte("0123456789abcde"), 70_000)
		s := &sender{length: len(file), run: echo}
		s.send(t, 0, bytes.NewReader(file[:500_000]), 202, "")
		if code, got := s.as("ann", 400_000, bytes.NewReader(file[400_000:])); code != 201 || got != string(file) {
			t.Errorf("got %d with %d bytes", code, len(got))
		}
		time.Sleep(time.Hour)
	})
}

func TestPiecesRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &sender{length: 10, run: func(w http.ResponseWriter, r *http.Request) { writeError(w, Conflict("name_taken", "Taken")) }}
		s.send(t, 0, strings.NewReader("0123"), 409, "name_taken")
		s.send(t, 0, strings.NewReader("01234567890"), 413, "too_large")
		s.send(t, 11, strings.NewReader(""), 400, "invalid_request")
		time.Sleep(time.Hour)

		s = &sender{length: 4, run: func(http.ResponseWriter, *http.Request) { panic("hunter2") }}
		s.send(t, 0, strings.NewReader("0123"), 500, "internal")
		time.Sleep(time.Hour)
	})
}

func TestPiecesWithSlowEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &sender{length: 4, run: func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			time.Sleep(290 * time.Second)
			if r.Context().Err() != nil {
				t.Error("the handler was stopped")
			}
			w.WriteHeader(204)
		}}
		s.send(t, 0, strings.NewReader("0123"), 202, "")
		tries := 1
		for code := 202; code == 202; tries++ {
			code, _ = s.as("ann", 4, strings.NewReader(""))
			if code != 202 && code != 204 {
				t.Fatalf("got %d", code)
			}
		}
		if tries != 12 {
			t.Errorf("asked %d times", tries)
		}
		time.Sleep(time.Hour)
	})
}

func TestPiecesGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got error
		s := &sender{length: 10, run: func(w http.ResponseWriter, r *http.Request) { _, got = io.ReadAll(r.Body) }}
		s.send(t, 0, strings.NewReader("0123"), 202, "")
		time.Sleep(nextPiece + time.Second)
		synctest.Wait()
		if !errors.Is(got, context.Canceled) {
			t.Errorf("the handler got %v", got)
		}
		s.send(t, 4, strings.NewReader("4567"), 409, "offset_mismatch")
		time.Sleep(time.Hour)
	})
}
