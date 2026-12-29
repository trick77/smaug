package httpapi

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// compressMin is the smallest body worth it: below, the answer fits one packet either way.
const compressMin = 1024

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// compressed gzips next's answers for a client that takes it. Not for /api/agent/: its answers are a few bytes.
func compressed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// On the plain answer too: a cache must not give one client the other's.
		w.Header().Add("Vary", "Accept-Encoding")
		// A range is one of the plain bytes.
		if r.Method == http.MethodHead || r.Header.Get("Range") != "" ||
			!acceptsGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{ResponseWriter: w}
		next.ServeHTTP(cw, r)
		// Not deferred: after a panic nothing is committed that was not yet, so the 500 still goes out.
		cw.close()
	})
}

// acceptsGzip reports whether an Accept-Encoding allows gzip: by name, else by "*", and not with q=0.
func acceptsGzip(values []string) bool {
	any := false
	for _, part := range strings.Split(strings.Join(values, ","), ",") {
		name, params, _ := strings.Cut(part, ";")
		q := 1.0
		if key, value, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(key), "q") {
			var err error
			if q, err = strconv.ParseFloat(strings.TrimSpace(value), 64); err != nil {
				q = 0
			}
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "gzip":
			return q > 0
		case "*":
			any = q > 0
		}
	}
	return any
}

// compressible reports whether a type is text; images and fonts are compressed already.
func compressible(contentType string) bool {
	t, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch t {
	case "application/json", "application/javascript", "application/manifest+json", "image/svg+xml":
		return true
	}
	return strings.HasPrefix(t, "text/")
}

// compressWriter decides at the first byte of the body whether to gzip: the header is held until then.
type compressWriter struct {
	http.ResponseWriter
	// status is the held one, 0 before WriteHeader.
	status  int
	started bool
	// zw is nil for a plain answer.
	zw *gzip.Writer
}

// Unwrap is for http.ResponseController and kit's MaxBody.
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) WriteHeader(status int) {
	if status >= 100 && status <= 199 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status == 0 {
		w.status = status
	}
}

func (w *compressWriter) Write(p []byte) (int, error) {
	w.start(p)
	if w.zw != nil {
		return w.zw.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// FlushError sends what is written so far.
func (w *compressWriter) FlushError() error {
	w.start(nil)
	if w.zw != nil {
		if err := w.zw.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// start sends the header; first is the body's beginning.
func (w *compressWriter) start(first []byte) {
	if w.started {
		return
	}
	w.started = true
	if w.status == 0 {
		w.status = http.StatusOK
	}
	h := w.Header()
	if _, ok := h["Content-Type"]; !ok && len(first) > 0 {
		// net/http would look at the compressed bytes.
		h.Set("Content-Type", http.DetectContentType(first))
	}
	size := len(first)
	if n, err := strconv.Atoi(h.Get("Content-Length")); err == nil {
		size = n
	}
	if size >= compressMin && h.Get("Content-Encoding") == "" && h.Get("Content-Range") == "" &&
		compressible(h.Get("Content-Type")) {
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		// A strong tag promises the same bytes.
		if tag := h.Get("ETag"); strings.HasPrefix(tag, `"`) {
			h.Set("ETag", "W/"+tag)
		}
		w.zw = gzipWriters.Get().(*gzip.Writer)
		w.zw.Reset(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(w.status)
}

// close ends the answer. One without a body has its header sent now.
func (w *compressWriter) close() {
	if !w.started && w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
	if w.zw != nil {
		// A client that is gone: nobody is left to tell.
		_ = w.zw.Close()
		gzipWriters.Put(w.zw)
	}
}
