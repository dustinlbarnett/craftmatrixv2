package httpapi

import (
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// Patient reads the body of an upload. It ends the request when the browser
// has been silent for too long, because a lost connection would otherwise keep
// the upload busy.
type Patient struct {
	body  io.Reader
	c     *http.ResponseController
	quiet time.Duration
	read  atomic.Int64
}

func NewPatient(q *Request, quiet time.Duration) *Patient {
	return &Patient{body: q.Body, c: http.NewResponseController(q.W), quiet: quiet}
}

// Received returns the number of bytes so far.
func (p *Patient) Received() int64 { return p.read.Load() }

func (p *Patient) Read(b []byte) (int, error) {
	p.c.SetReadDeadline(time.Now().Add(p.quiet))
	n, err := p.body.Read(b)
	p.read.Add(int64(n))
	if err == io.EOF {
		p.c.SetReadDeadline(time.Time{})
	}
	return n, err
}
