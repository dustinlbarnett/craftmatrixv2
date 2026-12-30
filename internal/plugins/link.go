package plugins

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"craftmatrix/internal/lifecycle"
	"craftmatrix/internal/platform/httpapi"
)

// An Admin can give a link to an add-on. The address comes from outside, so it
// must not lead into the network of the control plane. What counts is the
// address that is really connected to, after every redirect and DNS lookup.

// curseHosts belong to CurseForge and MCPEDL. Their terms forbid programs to
// read the sites, so files come from there only through the API of CurseForge.
var curseHosts = []string{"curseforge.com", "forgecdn.net", "mcpedl.com", "overwolf.com"}

var addonPage = regexp.MustCompile(`^/minecraft-bedrock/addons/([a-z0-9-]{1,200})(?:/(?:files|download)(?:/([0-9]{1,18}))?)?/?$`)

func isCurse(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return slices.ContainsFunc(curseHosts, func(h string) bool { return host == h || strings.HasSuffix(host, "."+h) })
}

var (
	errCurseLink = httpapi.Conflict("link_refused", "CurseForge and MCPEDL do not allow programs to take files from their sites. Download the file there, and then upload it")
	errPrivate   = httpapi.Conflict("link_refused", "This link leads into a private network. Only addresses on the internet work")
)

// notPublic are networks that netip does not know as private, or that reach
// other addresses through a translation.
var notPublic = func() (out []netip.Prefix) {
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "5f00::/16", "fec0::/10"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

func isPublic(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && a.Zone() == "" && !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

// newLinks makes the client for links. allowed says which addresses it may
// connect to.
func newLinks(allowed func(netip.AddrPort) bool) *http.Client {
	d := net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// This runs after the lookup, with the address of the connection.
		if a, err := netip.ParseAddrPort(address); err != nil || !allowed(a) {
			return errPrivate
		}
		return nil
	}}
	return &http.Client{
		// Without a proxy, which would make the connection in our place.
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: true},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return httpapi.Conflict("link_refused", "This link leads from one address to the next without an end")
			}
			r.Header.Del("Referer")
			return checkLink(r.URL)
		},
	}
}

func publicOnly(a netip.AddrPort) bool { return a.Port() == 443 && isPublic(a.Addr()) }

func checkLink(u *url.URL) error {
	switch {
	case u.Scheme != "https" || u.Hostname() == "":
		return httpapi.Conflict("link_refused", "Only links that begin with https:// work")
	case u.Port() != "" && u.Port() != "443":
		return httpapi.Conflict("link_refused", "A link with a port in it does not work")
	case u.User != nil:
		return httpapi.Conflict("link_refused", "A link with a password in it does not work")
	case isCurse(u.Hostname()):
		return errCurseLink
	}
	return nil
}

// fetchLink downloads the add-on that a link leads to.
func (s *Service) fetchLink(ctx context.Context, link string) (got received, name string, err error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return got, "", httpapi.Conflict("link_refused", "This is not a link")
	}
	if u.Scheme == "https" && slices.Contains([]string{"curseforge.com", "www.curseforge.com"}, strings.ToLower(u.Hostname())) {
		if m := addonPage.FindStringSubmatch(u.Path); m != nil {
			return s.fetchPage(ctx, m[1], m[2])
		}
	}
	if err := checkLink(u); err != nil {
		return got, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute+lifecycle.MaxAddon>>20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return got, "", httpapi.Conflict("link_refused", "This is not a link")
	}
	req.Header.Set("User-Agent", s.UserAgent)
	res, err := s.links.Do(req)
	if err != nil {
		var known *httpapi.Error
		if errors.As(err, &known) {
			return got, "", known
		}
		if ctx.Err() == context.Canceled {
			return got, "", ctx.Err()
		}
		slog.Warn("opening the link to an add-on", "host", u.Hostname(), "error", errors.Unwrap(err))
		return got, "", httpapi.Conflict("source_unavailable", "The site of this link does not answer")
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch {
	case res.StatusCode != http.StatusOK:
		return got, "", httpapi.Conflict("source_unavailable", fmt.Sprintf("The site of this link answers with the error %d instead of a file", res.StatusCode))
	case kind == "text/html":
		return got, "", httpapi.Conflict("archive_invalid", "This link leads to a web page and not to a file. Copy the address of its download button")
	case res.ContentLength > lifecycle.MaxAddon:
		return got, "", tooLarge(lifecycle.MaxAddon)
	}
	got, err = s.files.receive(res.Body, nil, lifecycle.MaxAddon)
	var known *httpapi.Error
	var disk *os.PathError
	if err != nil && !errors.As(err, &known) && !errors.As(err, &disk) && ctx.Err() != context.Canceled {
		err = httpapi.Conflict("source_unavailable", "The site of this link stopped sending the file")
	}
	return got, linkName(res, u), err
}

// linkName is what the file is called. The name in the first link is better
// than none, because downloads often end at an address without one.
func linkName(res *http.Response, first *url.URL) string {
	_, says, _ := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
	for _, name := range []string{says["filename"], path.Base(res.Request.URL.Path), path.Base(first.Path)} {
		name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == utf8.RuneError {
				return -1
			}
			return r
		}, path.Base(strings.ReplaceAll(name, `\`, "/")))
		switch strings.ToLower(path.Ext(name)) {
		case ".mcaddon", ".mcpack", ".zip":
			if utf8.RuneCountInString(name) <= 200 {
				return name
			}
		}
	}
	return "add-on.mcaddon"
}

// fetchPage gets the add-on of a page on CurseForge through its API. It needs a
// key that can search, because only a search knows the names in addresses.
func (s *Service) fetchPage(ctx context.Context, slug, fileID string) (got received, name string, err error) {
	key, err := s.curseKey(ctx)
	var found []curseMod
	if err == nil {
		found, _, err = s.curseforge.find(ctx, key, "addon", query{Sort: byDownloads}, 0, url.Values{"slug": {slug}})
	}
	var e *httpapi.Error
	if errors.As(err, &e) && (e.Code == "source_key_missing" || e.Code == "source_key_rejected") {
		return got, "", httpapi.Conflict(e.Code, "A link to CurseForge needs an API key that can search. Without one, download the file there, and then upload it")
	}
	if err != nil {
		return got, "", err
	}
	at := slices.IndexFunc(found, func(m curseMod) bool { return path.Base(s.curseforge.convertMod(m).URL) == slug })
	if at < 0 {
		return got, "", httpapi.NotFound("add-on on CurseForge")
	}
	id := s.curseforge.convertMod(found[at]).ID
	if fileID == "" {
		list, err := s.curseforge.filesOf(ctx, key, curseAddons, id)
		if err != nil {
			return got, "", err
		}
		if fileID = newestAddon(list); fileID == "" {
			return got, "", httpapi.Conflict("archive_invalid", "This add-on has no file that can be used here")
		}
	}
	return s.fetchAddon(ctx, id, fileID)
}

// newestAddon prefers a finished file that its author lets us download.
func newestAddon(list []worldRelease) string {
	best, points := "", 0
	for _, r := range list { // the newest comes first
		if addonProblem(r) != nil {
			continue
		}
		p := 1
		if r.ManualURL == "" {
			p += 2
			if r.Channel == "release" {
				p++
			}
		}
		if p > points {
			best, points = r.ID, p
		}
	}
	return best
}
