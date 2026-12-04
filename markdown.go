package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
)

// Markdown files open in a viewer: the file rendered as a page, for the owner
// under /files/ and for anyone with its share link. ?raw=1 shows the text and
// ?download=1 downloads it. Requests that don't ask for HTML (curl, scripts,
// range reads) get the file itself, as before.

const maxMarkdownView = 8 << 20 // bigger files are served as text

var markdownExts = map[string]bool{".md": true, ".markdown": true, ".mdown": true, ".mkd": true, ".mkdn": true}

func isMarkdown(name string) bool { return markdownExts[strings.ToLower(path.Ext(name))] }

// goldmark's defaults leave out raw HTML and drop unsafe link targets
// (javascript: and the like), and nothing in a file can turn that off.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM, extension.Footnote),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

// wantsViewer says whether a request for a Markdown file gets the viewer: a
// browser opening the page, not a download, a range read or a program.
func wantsViewer(r *http.Request) bool {
	q := r.URL.Query()
	return !q.Has("raw") && !q.Has("download") && r.Header.Get("Range") == "" &&
		strings.Contains(r.Header.Get("Accept"), "text/html")
}

// readSmall returns the contents of the file t points to, if it is at most max
// bytes.
func (s *server) readSmall(t *target, max int64) ([]byte, bool) {
	if t.isDir {
		return nil, false
	}
	var rc io.ReadCloser
	if !t.inZip {
		if t.size > max {
			return nil, false
		}
		f, err := os.Open(t.fsPath)
		if err != nil {
			return nil, false
		}
		rc = f
	} else {
		a, err := s.zips.open(t.fsPath)
		if err != nil {
			return nil, false
		}
		defer s.zips.release(a)
		zf := a.files[t.inner]
		if zf == nil || zf.UncompressedSize64 > uint64(max) {
			return nil, false
		}
		if rc, err = zf.Open(); err != nil {
			return nil, false
		}
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, false
	}
	return b, true
}

func newNonce() string {
	b := make([]byte, 16)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// serveMarkdown shows the Markdown file t (at rel) in the viewer and returns
// true, or returns false so the caller serves the file as is. shared means the
// request came through the file's share link, without a login.
func (s *server) serveMarkdown(w http.ResponseWriter, r *http.Request, t *target, rel string, shared bool) bool {
	name := path.Base(rel)
	if t.isDir || !isMarkdown(name) {
		return false
	}
	w.Header().Add("Vary", "Accept")
	if !wantsViewer(r) {
		return false
	}
	src, ok := s.readSmall(t, maxMarkdownView)
	if !ok || !looksLikeText(src) {
		return false
	}
	var body bytes.Buffer
	if err := markdown.Convert(src, &body); err != nil {
		log.Printf("markdown %s: %v", rel, err)
		return false
	}

	data := map[string]any{"Name": name, "Shared": shared, "HTML": template.HTML(body.String())}
	h := w.Header()
	h.Set("Cache-Control", "private, no-cache")
	const policy = "default-src 'none'; img-src * data:; media-src * data:; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; "
	if shared {
		// No scripts, and an opaque origin: the page can't act as the site.
		h.Set("Content-Security-Policy", policy+"form-action 'none'; sandbox allow-popups allow-popups-to-escape-sandbox allow-downloads")
	} else {
		nonce := newNonce()
		h.Set("Content-Security-Policy", policy+"form-action 'self'; script-src 'nonce-"+nonce+"'")
		file := "/files/" + escapePath(rel)
		data["Nonce"] = nonce
		data["Crumbs"] = crumbsFor(parentRel(rel))
		data["Raw"] = file + "?raw=1"
		data["Download"] = file + "?download=1"
		data["Share"] = s.shares.url(s.cfg.PublicURL, rel)
		if !t.inZip && t.size <= maxTextSize {
			data["Edit"] = "/edit/" + escapePath(rel)
		}
	}
	s.render(w, "markdown", data)
	return true
}
