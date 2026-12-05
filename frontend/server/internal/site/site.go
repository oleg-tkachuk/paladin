// Package site serves the console's static export (ADR-0049).
//
// The export holds one page per route, a dynamic segment built once under a
// placeholder: /tenants/[id]/billing is tenants/_/billing.html. A request is
// resolved segment by segment, a segment matching a literal entry first and
// the placeholder otherwise, the way the router prefers a static route to a
// dynamic one. A path no route matches is not found.
//
// The client router asks for a page's RSC payload at the page's path plus
// ".txt", and marks the request with the RSC header; an id that itself ends in
// ".txt" is a page like any other, so the header, not the suffix, decides.
//
// The router also strips a trailing ".txt" from the address it loads on
// (Next 16, route-params.js urlToUrlWithoutFlightMarker), so a page whose last
// segment ends in ".txt" — an object named report.txt — would read the wrong
// id. Such a page is redirected to the same address with the dot encoded
// (TxtRedirect), which the router leaves alone and the page decodes.
package site

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	// RSCHeader marks the client router's request for a page's payload.
	RSCHeader = "RSC"

	htmlExt  = ".html"
	rscExt   = ".txt"
	indexDoc = "index"
	// notFoundDoc is the export's own 404 page.
	notFoundDoc = "404.html"

	// immutablePrefix holds content-hashed files, which never change under a
	// name.
	immutablePrefix   = "_next/static/"
	cacheImmutable    = "public, max-age=31536000, immutable"
	cacheRevalidate   = "no-cache"
	etagHashBytes     = 16
	defaultMediaType  = "application/octet-stream"
	segmentSeparator  = "/"
	headerCache       = "Cache-Control"
	headerContentType = "Content-Type"
	headerETag        = "ETag"
	headerEncoding    = "Content-Encoding"
	headerAccept      = "Accept-Encoding"
	headerVary        = "Vary"
	encodingGzip      = "gzip"
	// gzipETagSuffix marks the compressed variant's ETag apart from the
	// identity one: the two are different bytes.
	gzipETagSuffix = "-gz"
	// qualityZero is an Accept-Encoding entry refusing the coding.
	qualityZero = "q=0"
)

// compressible are the types worth compressing; the rest (images, fonts)
// already are.
var compressible = map[string]bool{
	".html": true, ".txt": true, ".js": true, ".css": true,
	".json": true, ".svg": true, ".map": true, ".ico": true,
}

// mediaTypes covers what the export holds that Go's built-in table may not
// know where the image carries no mime.types.
var mediaTypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".txt":   "text/plain; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".svg":   "image/svg+xml",
	".ico":   "image/x-icon",
	".png":   "image/png",
	".woff2": "font/woff2",
	".map":   "application/json",
}

// Site is an export ready to serve.
type Site struct {
	files       fs.FS
	placeholder string
	etags       map[string]string
	// gzipped holds each compressible file compressed once, at start, where
	// that is smaller.
	gzipped map[string][]byte
	// scripts holds, for each page, the CSP sources of its inline scripts.
	scripts map[string][]string
}

// New indexes the export: every file's ETag is its content hash, computed
// once here. It fails when the export has no index page, which means the
// build did not reach the image.
func New(files fs.FS, placeholder string) (*Site, error) {
	s := &Site{files: files, placeholder: placeholder, etags: map[string]string{},
		gzipped: map[string][]byte{}, scripts: map[string][]string{}}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		s.etags[name] = `"` + hex.EncodeToString(sum[:etagHashBytes]) + `"`
		if path.Ext(name) == htmlExt {
			s.scripts[name] = InlineScriptSources(body)
		}
		if compressible[path.Ext(name)] {
			gz, err := compress(body)
			if err != nil {
				return fmt.Errorf("compress %s: %w", name, err)
			}
			if len(gz) < len(body) {
				s.gzipped[name] = gz
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("index the export: %w", err)
	}
	if _, ok := s.etags[indexDoc+htmlExt]; !ok {
		return nil, fmt.Errorf("the export has no %s%s", indexDoc, htmlExt)
	}
	return s, nil
}

// Scripts is the CSP sources of the inline scripts in the file a request
// was served, for its script-src: none for a file that is not a page.
func (s *Site) Scripts(name string) []string { return s.scripts[name] }

// cspHashPrefix and cspHashSuffix wrap a script's base64 SHA-256 as a CSP
// source.
const (
	cspHashPrefix = "'sha256-"
	cspHashSuffix = "'"
)

// InlineScriptSources is the CSP hash source of every inline script in page,
// in document order and without repeats. The export's pages each carry their
// own bootstrap scripts, so a page's policy allows exactly what it holds and
// no 'unsafe-inline'. A script with a src is covered by 'self'. The text is
// taken as the browser hashes it: the element's raw content, newlines
// normalised, which the tokenizer does for raw-text elements.
func InlineScriptSources(page []byte) []string {
	var sources []string
	seen := map[string]bool{}
	z := html.NewTokenizer(bytes.NewReader(page))
	inScript := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return sources
		case html.StartTagToken:
			tok := z.Token()
			inScript = tok.DataAtom == atom.Script && !hasAttr(tok, "src")
		case html.TextToken:
			if !inScript {
				continue
			}
			sum := sha256.Sum256(z.Text())
			src := cspHashPrefix + base64.StdEncoding.EncodeToString(sum[:]) + cspHashSuffix
			if !seen[src] {
				seen[src] = true
				sources = append(sources, src)
			}
		default:
			inScript = false
		}
	}
}

func hasAttr(tok html.Token, key string) bool {
	for _, a := range tok.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// Files is how many files the export holds.
func (s *Site) Files() int { return len(s.etags) }

// segment is one path segment: the entry it may name in the export, and
// whether its value ends in the RSC suffix.
type segment struct {
	// name is the decoded segment, or "" when it cannot name an entry: only
	// the placeholder can stand for it.
	name string
	txt  bool
}

func segments(escapedPath string) []segment {
	var segs []segment
	for _, raw := range strings.Split(escapedPath, segmentSeparator) {
		if raw == "" {
			continue
		}
		value, err := url.PathUnescape(raw)
		if err != nil {
			value = raw
		}
		seg := segment{name: value, txt: strings.HasSuffix(value, rscExt)}
		if err != nil || strings.Contains(value, segmentSeparator) || value == "." || value == ".." {
			seg.name = ""
		}
		segs = append(segs, seg)
	}
	return segs
}

// Resolve names the file a request path is served from, or false.
func (s *Site) Resolve(escapedPath string, rsc bool) (string, bool) {
	// The router asks for the payload of a page addressed with a trailing
	// slash at index.txt below it, as TxtRedirect addresses one: the page's
	// own payload.
	if page, ok := strings.CutSuffix(escapedPath, segmentSeparator+indexDoc+rscExt); rsc && ok && page != "" {
		escapedPath = page + rscExt
	}
	segs := segments(escapedPath)
	if len(segs) == 0 {
		return s.leafAtRoot(rsc)
	}
	return s.walk(".", segs, rsc)
}

// TxtRedirect is where a page request whose address ends in ".txt" goes
// instead: the same address with a trailing slash, which the router keeps
// apart from its own ".txt" payload marker. False when the path is no page,
// already ends in a slash, or names a file the export holds.
//
// Not the dot percent-encoded: %2E escapes an unreserved character, which a
// proxy may decode on the way in (RFC 3986 §6.2.2.2), and the ingress does,
// so the encoded address came back as the one redirected from.
func (s *Site) TxtRedirect(escapedPath string) (string, bool) {
	if !strings.HasSuffix(escapedPath, rscExt) {
		return "", false
	}
	file, ok := s.Resolve(escapedPath, false)
	if !ok || !strings.HasSuffix(file, htmlExt) {
		return "", false
	}
	return escapedPath + segmentSeparator, true
}

func (s *Site) leafAtRoot(rsc bool) (string, bool) {
	name := indexDoc + htmlExt
	if rsc {
		name = indexDoc + rscExt
	}
	_, ok := s.etags[name]
	return name, ok
}

func (s *Site) walk(dir string, segs []segment, rsc bool) (string, bool) {
	seg, rest := segs[0], segs[1:]
	if len(rest) == 0 {
		return s.leaf(dir, seg, rsc)
	}
	for _, name := range s.candidates(seg.name) {
		if found, ok := s.walk(path.Join(dir, name), rest, rsc); ok {
			return found, true
		}
	}
	return "", false
}

// leaf is the file for the last segment: the file it names, else its page.
func (s *Site) leaf(dir string, seg segment, rsc bool) (string, bool) {
	var tries []string
	if seg.name != "" {
		tries = append(tries, path.Join(dir, seg.name))
	}
	switch {
	case !rsc:
		for _, name := range s.candidates(seg.name) {
			tries = append(tries, path.Join(dir, name+htmlExt))
		}
	case seg.txt:
		tries = append(tries, path.Join(dir, s.placeholder+rscExt))
	}
	for _, name := range tries {
		if _, ok := s.etags[name]; ok {
			return name, true
		}
	}
	return "", false
}

// candidates are the entries a segment may match, the literal first.
func (s *Site) candidates(seg string) []string {
	if seg == "" || seg == s.placeholder {
		return []string{s.placeholder}
	}
	return []string{seg, s.placeholder}
}

// Serve writes the file a request resolves to, or the export's 404 page.
// page, when not nil, is called with the file's name before anything is
// written, so the caller can set headers that depend on it.
func (s *Site) Serve(w http.ResponseWriter, r *http.Request, page func(name string)) (name string, found bool) {
	name, found = s.Resolve(r.URL.EscapedPath(), r.Header.Get(RSCHeader) != "")
	status := http.StatusOK
	if !found {
		name, status = notFoundDoc, http.StatusNotFound
		if _, ok := s.etags[name]; !ok {
			http.NotFound(w, r)
			return "", false
		}
	}
	body, err := fs.ReadFile(s.files, name)
	if err != nil {
		// Indexed at start from the same embedded tree: unreachable unless the
		// tree changed under the process.
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return name, false
	}
	if page != nil {
		page(name)
	}
	h := w.Header()
	h.Set(headerContentType, mediaType(name))
	if strings.HasPrefix(name, immutablePrefix) {
		h.Set(headerCache, cacheImmutable)
	} else {
		h.Set(headerCache, cacheRevalidate)
	}
	if status != http.StatusOK {
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return name, false
	}
	etag := s.etags[name]
	if gz, ok := s.gzipped[name]; ok {
		h.Add(headerVary, headerAccept)
		if acceptsGzip(r.Header.Values(headerAccept)) {
			h.Set(headerEncoding, encodingGzip)
			body = gz
			etag = strings.TrimSuffix(etag, `"`) + gzipETagSuffix + `"`
		}
	}
	h.Set(headerETag, etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	return name, true
}

func compress(body []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(body); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// acceptsGzip reports an Accept-Encoding that takes gzip.
func acceptsGzip(values []string) bool {
	for _, v := range values {
		for _, entry := range strings.Split(v, ",") {
			coding, params, _ := strings.Cut(strings.TrimSpace(entry), ";")
			if strings.EqualFold(strings.TrimSpace(coding), encodingGzip) &&
				strings.ReplaceAll(strings.TrimSpace(params), " ", "") != qualityZero {
				return true
			}
		}
	}
	return false
}

func mediaType(name string) string {
	ext := path.Ext(name)
	if t, ok := mediaTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return defaultMediaType
}
