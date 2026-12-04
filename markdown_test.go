package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownViewer(t *testing.T) {
	s, h, root := newTestServer(t)
	c := login(t, h)
	src := "# Title\n\nHello **world** <script>alert(1)</script> ₹\n\n" +
		"| a | b |\n|---|---|\n| 1 | 2 |\n\n- [x] done\n\n[bad](javascript:alert(1))\n"
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	browser := map[string]string{"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"}

	// A browser opening the file gets the rendered page.
	rec := do(h, "GET", "/files/notes.md", nil, browser, c)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("viewer: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{`<h1 id="title">Title</h1>`, "<strong>world</strong>", "<table>", `type="checkbox"`, "₹",
		`href="/edit/notes.md"`, `href="/files/notes.md?raw=1"`, `href="/files/notes.md?download=1"`, "/share/", "Log out"} {
		if !strings.Contains(body, want) {
			t.Errorf("viewer page lacks %q", want)
		}
	}
	for _, bad := range []string{"<script>alert", "javascript:"} {
		if strings.Contains(body, bad) {
			t.Errorf("viewer page contains %q", bad)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'nonce-") || !strings.Contains(body, `<script nonce="`) {
		t.Errorf("viewer scripts not locked to a nonce: %q", csp)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept") {
		t.Error("viewer response doesn't vary on Accept")
	}

	// Raw, downloads, programs and range reads get the file itself.
	for _, tc := range []struct {
		target string
		hdr    map[string]string
		ctype  string
		code   int
	}{
		{"/files/notes.md?raw=1", browser, "text/plain; charset=utf-8", 200},
		{"/files/notes.md?download=1", browser, "text/markdown; charset=utf-8", 200},
		{"/files/notes.md", map[string]string{"Accept": "*/*"}, "text/markdown; charset=utf-8", 200},
		{"/files/notes.md", nil, "text/markdown; charset=utf-8", 200},
		{"/files/notes.md", map[string]string{"Accept": "text/html", "Range": "bytes=0-6"}, "text/markdown; charset=utf-8", 206},
	} {
		rec := do(h, "GET", tc.target, nil, tc.hdr, c)
		want := src
		if tc.code == 206 {
			want = src[:7]
		}
		if rec.Code != tc.code || rec.Body.String() != want || rec.Header().Get("Content-Type") != tc.ctype {
			t.Errorf("%s %v: got %d %q %q", tc.target, tc.hdr, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
	}

	// The share link shows the viewer without a login: no scripts, no site
	// navigation, and a sandboxed origin.
	share := strings.TrimPrefix(s.shares.url(testURL, "notes.md"), testURL)
	rec = do(h, "GET", share, nil, browser, nil)
	body = rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `<h1 id="title">Title</h1>`) {
		t.Fatalf("shared viewer: %d %s", rec.Code, body)
	}
	for _, bad := range []string{"<script", "/files/", "/edit/", "Log out"} {
		if strings.Contains(body, bad) {
			t.Errorf("shared viewer contains %q", bad)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || strings.Contains(csp, "script-src") {
		t.Errorf("shared viewer CSP: %q", csp)
	}
	if rec := do(h, "GET", share+"?raw=1", nil, browser, nil); rec.Body.String() != src {
		t.Errorf("shared raw: %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(h, "GET", share, nil, nil, nil); rec.Body.String() != src {
		t.Errorf("shared, no Accept: %d %q", rec.Code, rec.Body.String())
	}

	// Inside a zip: rendered, but not editable.
	writeZip(t, filepath.Join(root, "docs.zip"), map[string][]byte{"a/README.md": []byte("# Zipped\n")}, zip.Deflate)
	rec = do(h, "GET", "/files/docs.zip/a/README.md", nil, browser, c)
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `<h1 id="zipped">Zipped</h1>`) || strings.Contains(body, "/edit/") {
		t.Errorf("zip viewer: %d %s", rec.Code, body)
	}
	rec = do(h, "GET", strings.TrimPrefix(s.shares.url(testURL, "docs.zip/a/README.md"), testURL), nil, browser, nil)
	if !strings.Contains(rec.Body.String(), `<h1 id="zipped">Zipped</h1>`) {
		t.Errorf("shared zip viewer: %d %s", rec.Code, rec.Body.String())
	}

	// Not text: served as is.
	os.WriteFile(filepath.Join(root, "bin.md"), []byte{0, 1, 2}, 0o644)
	if rec := do(h, "GET", "/files/bin.md", nil, browser, c); rec.Body.String() != "\x00\x01\x02" {
		t.Errorf("binary .md: %d %q", rec.Code, rec.Body.String())
	}

	// Other files are unchanged, and the editor links to the viewer.
	os.WriteFile(filepath.Join(root, "plain.txt"), []byte("hi"), 0o644)
	if rec := do(h, "GET", "/files/plain.txt", nil, browser, c); rec.Body.String() != "hi" {
		t.Errorf("txt: %d %q", rec.Code, rec.Body.String())
	}
	body = do(h, "GET", "/edit/notes.md", nil, nil, c).Body.String()
	if !strings.Contains(body, `href="/files/notes.md">View</a>`) || !strings.Contains(body, `href="/files/notes.md?raw=1">Raw</a>`) {
		t.Errorf("editor links: %s", body)
	}
	if body := do(h, "GET", "/edit/plain.txt", nil, nil, c).Body.String(); strings.Contains(body, ">View</a>") {
		t.Error("editor offers View for a .txt file")
	}
}
