/**
##
## OverDrive 2026
## All Technical rights reserved
##
## logging_middleware.go - Logs inbound HTTP requests with status and duration.
##
*/

// Package httpinbound contains inbound HTTP handlers, middleware, and proxy adapters.

package httpinbound

import (
	"log"
	"net/http"
	"strconv"
	"time"
)

type statusRecorder struct {
	http.ResponseWriter
	statusCode int
}

func (r *statusRecorder) WriteHeader(statusCode int) {
	r.statusCode = statusCode
	r.ResponseWriter.WriteHeader(statusCode)
}

// Flush forwards to the underlying ResponseWriter's Flush, if it implements
// http.Flusher. Streamed responses need the flush to reach the real writer:
// embedding the http.ResponseWriter INTERFACE only promotes the methods
// declared on that interface (Header/Write/WriteHeader) - it does NOT promote
// Flush(). httputil.ReverseProxy flushes through http.NewResponseController,
// which uses this method or, failing it, Unwrap below; a wrapper with neither
// buffers a response without a Content-Length until it completes.
// race-data-service's GET /race/replay streams its JSON dump that way;
// flush_passthrough_test.go guards the whole flush path. Any future
// ResponseWriter wrapper added to this package's middleware chain needs Flush
// or Unwrap (and, if ever needed, Hijack/Push/etc.).
func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter to http.ResponseController, so a handler behind
// the logger can still extend its write deadline (ExtendWriteDeadline) or flush.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func RequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, statusCode: http.StatusOK}

		next.ServeHTTP(recorder, r)

		log.Printf("%s %s status=%d duration=%s remote=%s", strconv.Quote(r.Method), strconv.Quote(r.URL.Path), recorder.statusCode, time.Since(start).Round(time.Millisecond), strconv.Quote(r.RemoteAddr))
	})
}
