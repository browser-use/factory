package githubclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A second read of an unchanged path sends the ETag and takes its answer from the first one.
func TestGetReusesAnswerOnNotModified(t *testing.T) {
	var full, confirmed int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			confirmed++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		full++
		w.Header().Set("ETag", `"v1"`)
		fmt.Fprint(w, `{"number":7}`)
	}))
	defer srv.Close()
	g := &Client{base: srv.URL, client: srv.Client()}
	for range 2 {
		var p Pull
		if err := g.Get(context.Background(), "/p", &p); err != nil || p.Number != 7 {
			t.Fatalf("got %+v, %v", p, err)
		}
	}
	if full != 1 || confirmed != 1 {
		t.Fatalf("full %d, confirmed %d", full, confirmed)
	}
}

// A finished job's log is read from GitHub once: the release pages ask for the same log every minute.
func TestJobLogReadOnce(t *testing.T) {
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		fmt.Fprint(w, "Releasing staging run 1 at abc")
	}))
	defer srv.Close()
	g := &Client{base: srv.URL, client: srv.Client()}
	for range 3 {
		if log, err := g.Text(context.Background(), "/repos/o/r/actions/jobs/1/logs"); err != nil || log != "Releasing staging run 1 at abc" {
			t.Fatalf("got %q, %v", log, err)
		}
	}
	if reads != 1 {
		t.Fatalf("read %d times", reads)
	}
}

// Sweeps skip a row with no repository and pull requests already deployed or closed.
func TestSavedReadsStayCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"`+r.URL.Path+`"`)
		fmt.Fprint(w, `{}`)
	}))
	defer srv.Close()
	g := &Client{base: srv.URL, client: srv.Client()}
	for i := range maxSavedReads + 50 {
		var p Pull
		if err := g.Get(context.Background(), fmt.Sprintf("/p/%d", i), &p); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.saved) != maxSavedReads {
		t.Fatalf("saved %d", len(g.saved))
	}
}

// Reads go where GITHUB_API_URL says, else to the API of GH_HOST (the route gh and the release train use), else the integration.
