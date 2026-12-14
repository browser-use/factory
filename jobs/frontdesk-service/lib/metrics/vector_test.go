package metrics

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

type countingBody struct {
	io.Reader
	read *int
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	*b.read += n
	return n, err
}

func (countingBody) Close() error { return nil }

type answer func(*http.Request) (*http.Response, error)

func (f answer) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The answer is read only up to the bound, not read whole and then refused.
func TestVectorBoundsTheAnswer(t *testing.T) {
	read := 0
	client := &http.Client{Transport: answer(func(*http.Request) (*http.Response, error) {
		body := countingBody{bytes.NewReader(bytes.Repeat([]byte("x"), 2*maxBody)), &read}
		return &http.Response{StatusCode: http.StatusOK, Body: body, Header: http.Header{}}, nil
	})}
	_, err := Vector(t.Context(), client, "http://metrics.invalid", "up", "")
	if err == nil || !strings.Contains(err.Error(), "MiB") {
		t.Fatalf("an answer over %d bytes must fail: %v", maxBody, err)
	}
	if read > maxBody+1 {
		t.Fatalf("read %d bytes of an oversized answer; the bound is %d", read, maxBody)
	}
}
