package apitest

import (
	"net/http"

	"craftmatrix/internal/platform/httpapi"
)

// Auth signs every request in as User, for tests of modules other than M1.
type Auth struct{ User httpapi.User }

func (a Auth) Authenticate(*http.Request) (*httpapi.User, error) {
	u := a.User
	u.Ready = true
	return &u, nil
}
func (Auth) CheckCSRF(*http.Request, string) bool { return true }
func (Auth) Denied(*httpapi.Request)              {}
