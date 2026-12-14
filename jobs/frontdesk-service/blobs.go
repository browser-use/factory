package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"
)

// blobStore keeps the bytes of task images. Production uses the Cloudflare R2 bucket factory-frontdesk, reached through
// the exe.dev object-storage integration, so no credentials sit on this VM; a directory stands in for it in tests.
// errBlobTooLarge says a blob is larger than a get reads.
var errBlobTooLarge = errors.New("over the read limit")

type blobStore interface {
	put(key string, data []byte, typ string) error
	// serve writes the blob, honouring Range, and reports false when there is none. A response without a Content-Type
	// gets the one the blob was stored with.
	serve(w http.ResponseWriter, r *http.Request, key string) bool
	// get returns the whole blob; a blob there is none of is an error that is os.ErrNotExist.
	get(key string) ([]byte, error)
	remove(key string)
}

// r2Blobs talks to a bucket URL such as https://storage.example.com/sample-bucket, which signs each request.
type r2Blobs struct {
	base   string
	client *http.Client
	limit  int // the most get reads
}

func newR2Blobs(base string) *r2Blobs {
	// no overall timeout, so a long video can stream and a write sets its own (see put); the service must still answer
	// within 20 seconds
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 20 * time.Second
	return &r2Blobs{base: base, client: &http.Client{Transport: tr}, limit: maxFileSize}
}

func (b *r2Blobs) put(key string, data []byte, typ string) error {
	// 20 seconds, and as long again for every 5 MiB, since chat media can reach 50 MiB
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second+time.Duration(len(data)>>20/5)*20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, b.base+"/"+key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", typ)
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode/100 != 2 {
		return &r2PutError{key: key, code: resp.StatusCode, status: resp.Status}
	}
	return nil
}

// r2PutError is a PUT that R2 answered with a status other than 2xx.
type r2PutError struct {
	key    string
	code   int
	status string
}

func (e *r2PutError) Error() string { return fmt.Sprintf("r2 put %s: %s", e.key, e.status) }

func (b *r2Blobs) serve(w http.ResponseWriter, r *http.Request, key string) bool {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, b.base+"/"+key, nil)
	if err != nil {
		return false
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
	case http.StatusNotFound:
		return false
	default:
		slog.Error(fmt.Sprintf("r2 get %s: %s", key, resp.Status))
		http.Error(w, "image storage unavailable", http.StatusBadGateway)
		return true
	}
	if typ := resp.Header.Get("Content-Type"); typ != "" && w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", typ)
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Etag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return true
}

func (b *r2Blobs) get(key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base+"/"+key, nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, os.ErrNotExist
	default:
		return nil, fmt.Errorf("r2 get %s: %s", key, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(b.limit)+1))
	if err == nil && len(data) > b.limit {
		err = fmt.Errorf("r2 get %s: %w (%d MiB)", key, errBlobTooLarge, b.limit>>20)
	}
	return data, err
}

func (b *r2Blobs) remove(key string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, b.base+"/"+key, nil)
	if err != nil {
		return
	}
	resp, err := b.client.Do(req)
	if err != nil {
		slog.Error(fmt.Sprintf("r2 delete %s: %v", key, err))
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		slog.Error(fmt.Sprintf("r2 delete %s: %s", key, resp.Status))
	}
}
