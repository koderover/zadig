package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const resourcePrefix = "/agent-resources/"

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dir := flag.String("dir", "/agent-resources", "directory containing agent release files")
	flag.Parse()

	if err := run(*addr, *dir, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "resource-server: %v\n", err)
		os.Exit(1)
	}
}

func run(addr, dir string, accessOut, errOut io.Writer) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open resource directory %q: %w", dir, err)
	}
	defer root.Close()

	srv := &http.Server{
		Addr:              addr,
		Handler:           newHandler(root, accessOut),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		fmt.Fprintf(accessOut, "%s event=startup addr=%s dir=%s\n", time.Now().UTC().Format(time.RFC3339), addr, dir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			fmt.Fprintf(errOut, "%s event=shutdown_error err=%v\n", time.Now().UTC().Format(time.RFC3339), err)
			return err
		}
		return nil
	}
}

func newHandler(root *os.Root, accessOut io.Writer) http.Handler {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			handleHealthz(w, r)
		case strings.HasPrefix(r.URL.Path, resourcePrefix):
			handleResource(root, w, r)
		default:
			http.NotFound(w, r)
		}
	})

	if accessOut == nil {
		return h
	}
	return accessLogMiddleware(h, accessOut)
}

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/healthz" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", "3")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, "ok\n")
	}
}

func handleResource(root *os.Root, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	if r.URL.RawPath != "" {
		rawName, ok := strings.CutPrefix(r.URL.RawPath, resourcePrefix)
		if !ok || !validFilename(rawName) {
			http.NotFound(w, r)
			return
		}
	}

	name, ok := strings.CutPrefix(r.URL.Path, resourcePrefix)
	if !ok || !validFilename(name) {
		http.NotFound(w, r)
		return
	}

	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	// Keep range offsets and the release manifest relative to the original binary.
	w.Header().Add("Vary", "Accept-Encoding")
	w.Header().Set("X-Zadig-File-Size", strconv.FormatInt(info.Size(), 10))
	filename := name
	if r.Header.Get("Range") == "" && acceptsGzip(r.Header) {
		compressed := "." + name + ".gz"
		if gz, err := root.Lstat(compressed); err == nil && gz.Mode().IsRegular() {
			filename, info = compressed, gz
		}
	}
	f, err := root.Open(filename)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	if filename != name {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	w.Header().Set("Content-Type", contentTypeFor(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func acceptsGzip(header http.Header) bool {
	for _, value := range header.Values("Accept-Encoding") {
		for coding := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				return true
			}
		}
	}
	return false
}

func validFilename(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	if strings.Contains(strings.ToLower(name), "%2f") || strings.Contains(strings.ToLower(name), "%5c") {
		return false
	}
	return path.Clean(name) == name
}

func contentTypeFor(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".sh", ".ps1":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	default:
		return "application/octet-stream"
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += int64(n)
	return n, err
}

func accessLogMiddleware(next http.Handler, out io.Writer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" && rec.status < http.StatusBadRequest {
			return
		}
		fmt.Fprintf(out, "%s method=%s path=%q status=%d bytes=%d duration=%s\n",
			start.UTC().Format(time.RFC3339),
			r.Method,
			r.URL.Path,
			rec.status,
			rec.bytes,
			time.Since(start).Round(time.Microsecond),
		)
	})
}
