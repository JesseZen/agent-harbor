package ociplugin

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
)

const (
	restV1 = "application/vnd.x.restic.rest.v1"
	restV2 = "application/vnd.x.restic.rest.v2"
)

type restServer struct {
	store  *store
	secret string
}

type pathKind int

const (
	pathInvalid pathKind = iota
	pathRoot
	pathList
	pathFile
)

func resticPath(path string) (key, kind string, shape pathKind) {
	switch path {
	case "/":
		return "", "", pathRoot
	case "/config":
		return "config", "", pathFile
	}
	key = strings.TrimPrefix(path, "/")
	kind, name, ok := strings.Cut(key, "/")
	if !ok {
		return "", "", pathInvalid
	}
	switch kind {
	case "data", "index", "keys", "locks", "snapshots":
		if name == "" {
			return key, kind, pathList
		}
		if hexID.MatchString(name) {
			return key, kind, pathFile
		}
	}
	return "", "", pathInvalid
}

func (s restServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, secret, ok := r.BasicAuth()
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte("harbor"))
	secretOK := subtle.ConstantTimeCompare([]byte(secret), []byte(s.secret))
	if !ok || userOK&secretOK != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="Agent Harbor backup"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	key, kind, shape := resticPath(r.URL.Path)
	if shape == pathInvalid || r.URL.RawPath != "" || (shape != pathRoot && (r.URL.RawQuery != "" || r.URL.ForceQuery)) {
		http.NotFound(w, r)
		return
	}
	switch shape {
	case pathRoot:
		switch {
		case r.Method == http.MethodPost && r.URL.RawQuery == "create=true":
			writeResult(w, s.store.submit(mutation{create: true}))
		case r.Method == http.MethodDelete && r.URL.RawQuery == "":
			http.Error(w, "repository deletion is unsupported", http.StatusNotImplemented)
		default:
			methodNotAllowed(w, "POST, DELETE")
		}
	case pathList:
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.list(w, r, kind)
	case pathFile:
		switch r.Method {
		case http.MethodHead, http.MethodGet:
			s.read(w, r, key)
		case http.MethodPost:
			s.upload(w, r, key)
		case http.MethodDelete:
			writeResult(w, s.store.submit(mutation{key: key, remove: true}))
		default:
			methodNotAllowed(w, "HEAD, GET, POST, DELETE")
		}
	}
}

func methodNotAllowed(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func writeResult(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusOK)
	case errors.Is(err, errConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errUninitialized):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type listEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (s restServer) list(w http.ResponseWriter, r *http.Request, kind string) {
	state, err := s.store.snapshot()
	if err != nil {
		writeResult(w, err)
		return
	}
	entries := make([]listEntry, 0)
	for path, f := range state.catalog.Files {
		if name, ok := strings.CutPrefix(path, kind+"/"); ok {
			entries = append(entries, listEntry{name, f.Size})
		}
	}
	slices.SortFunc(entries, func(a, b listEntry) int { return strings.Compare(a.Name, b.Name) })
	for _, accept := range r.Header.Values("Accept") {
		for media := range strings.SplitSeq(accept, ",") {
			m, params, err := mime.ParseMediaType(media)
			if err == nil && m == restV2 {
				q, hasWeight := params["q"]
				weight, _ := strconv.ParseFloat(q, 64)
				if !hasWeight || weight > 0 {
					w.Header().Set("Content-Type", restV2)
					_ = json.NewEncoder(w).Encode(entries)
					return
				}
			}
		}
	}
	w.Header().Set("Content-Type", restV1)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	_ = json.NewEncoder(w).Encode(names)
}

func (s restServer) upload(w http.ResponseWriter, r *http.Request, key string) {
	if s.store.unresolved.Load() {
		writeResult(w, errUncertain)
		return
	}
	state, err := s.store.snapshot()
	if err != nil {
		writeResult(w, err)
		return
	}
	if state.root == "" && (state.catalog.Files == nil || (key != "config" && !strings.HasPrefix(key, "keys/"))) {
		writeResult(w, errUninitialized)
		return
	}
	if r.ContentLength > maxUpload {
		http.Error(w, "restic upload exceeds 512 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	f, err := os.CreateTemp("", "ah-backup-oci-*")
	if err != nil {
		writeResult(w, errors.New("cannot create staged restic upload"))
		return
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(r.Body, maxUpload+1))
	closeErr := f.Close()
	if size > maxUpload {
		http.Error(w, "restic upload exceeds 512 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil || closeErr != nil {
		writeResult(w, errors.New("cannot stage restic upload"))
		return
	}
	digest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	if err := s.store.registry.ensureBlob(r.Context(), digest, fileBody(f.Name(), size)); err != nil {
		writeResult(w, err)
		return
	}
	writeResult(w, s.store.submit(mutation{key: key, file: fileRecord{digest, size}}))
}

func (s restServer) read(w http.ResponseWriter, r *http.Request, key string) {
	state, err := s.store.snapshot()
	if err != nil {
		writeResult(w, err)
		return
	}
	f, ok := state.catalog.Files[key]
	if !ok {
		if key == "config" && state.root != "" {
			writeResult(w, errors.New("OCI backup catalog is missing restic config"))
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if r.Method == http.MethodHead {
		if key == "config" {
			resp, err := s.store.registry.blob(r.Context(), http.MethodHead, f.Digest, "")
			if err != nil {
				writeResult(w, err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				writeResult(w, statusError("check restic config blob", resp))
				return
			}
			if err := checkBlobHeaders(resp, f.Digest, f.Size); err != nil {
				writeResult(w, err)
				return
			}
		}
		w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		return
	}
	s.download(w, r, f)
}

func (s restServer) download(w http.ResponseWriter, r *http.Request, f fileRecord) {
	rangeHeader := r.Header.Get("Range")
	status, length := http.StatusOK, f.Size
	var start int64
	var contentRange string
	if rangeHeader != "" {
		lo, hi, ok := parseRange(rangeHeader, f.Size)
		if !ok || len(r.Header.Values("Range")) != 1 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", f.Size))
			http.Error(w, "invalid byte range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start, length = lo, hi-lo+1
		status = http.StatusPartialContent
		contentRange = fmt.Sprintf("bytes %d-%d/%d", lo, hi, f.Size)
	}
	resp, err := s.store.registry.blob(r.Context(), http.MethodGet, f.Digest, rangeHeader)
	if err != nil {
		writeResult(w, err)
		return
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		if err := checkBlobHeaders(resp, f.Digest, f.Size); err != nil {
			writeResult(w, err)
			return
		}
		if _, err := io.CopyN(io.Discard, resp.Body, start); err != nil {
			writeResult(w, errors.New("OCI blob ended before the requested range"))
			return
		}
	case status == http.StatusPartialContent && resp.StatusCode == http.StatusPartialContent:
		if resp.Header.Get("Content-Range") != contentRange ||
			(resp.ContentLength >= 0 && resp.ContentLength != length) ||
			checkDigestHeader(resp, f.Digest) != nil {
			writeResult(w, errors.New("OCI blob returned a mismatched range"))
			return
		}
	default:
		writeResult(w, statusError("read OCI blob", resp))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	if contentRange != "" {
		w.Header().Set("Content-Range", contentRange)
	}
	w.WriteHeader(status)
	if _, err := io.CopyN(w, resp.Body, length); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func parseRange(header string, size int64) (int64, int64, bool) {
	spec, ok := strings.CutPrefix(header, "bytes=")
	first, last, hyphen := strings.Cut(spec, "-")
	if !ok || !hyphen || size == 0 {
		return 0, 0, false
	}
	if first == "" {
		suffix, err := strconv.ParseUint(last, 10, 63)
		if err != nil || suffix == 0 {
			return 0, 0, false
		}
		return max(0, size-int64(suffix)), size - 1, true
	}
	start, err := strconv.ParseUint(first, 10, 63)
	if err != nil || int64(start) >= size {
		return 0, 0, false
	}
	if last == "" {
		return int64(start), size - 1, true
	}
	end, err := strconv.ParseUint(last, 10, 63)
	if err != nil || end < start {
		return 0, 0, false
	}
	return int64(start), min(int64(end), size-1), true
}
