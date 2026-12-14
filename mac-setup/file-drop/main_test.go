package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileDrop(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	drop := spool{root: root, prefixes: []string{"builds", "recordings/demo"}}
	server := drop.routes()

	for _, test := range []struct {
		method, path, body string
		status             int
		response           string
	}{
		{"GET", "/health", "", 200, "ok\n"},
		{"PUT", "/files/builds/job/result", "result", 200, ""},
		{"GET", "/files/builds/job/result", "", 200, "result"},
		{"HEAD", "/files/builds/job/result", "", 200, ""},
		{"DELETE", "/files/builds/job/result", "", 204, ""},
		{"GET", "/files/builds/job/result", "", 404, ""},
		{"PUT", "/files/unknown/file", "data", 400, ""},
		{"PUT", "/files/builds/.part-file", "data", 400, ""},
		{"PUT", "/files/builds/%2e%2e/secret", "data", 400, ""},
		{"PUT", "/files/recordings/demo/clip", "data", 200, ""},
	} {
		request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		if response.Code != test.status || (test.response != "" && response.Body.String() != test.response) {
			t.Errorf("%s %s: got %d %q, want %d %q", test.method, test.path, response.Code, response.Body, test.status, test.response)
		}
	}

	unmanaged := filepath.Join(dir, "unmanaged")
	if err := os.WriteFile(unmanaged, []byte("leave this alone"), 0o600); err != nil {
		t.Fatal(err)
	}
	drop.prune(time.Now().Add(time.Hour))
	if _, err := os.Stat(filepath.Join(dir, "recordings/demo/clip")); !os.IsNotExist(err) {
		t.Fatalf("expired managed file remains: %v", err)
	}
	if _, err := os.Stat(unmanaged); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "builds", "escape")); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	server.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/files/builds/escape/secret", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("escaped the root: %d %q", response.Code, response.Body)
	}
}

func TestFileDropRejectsSymlinksInsideRoot(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	for _, subdir := range []string{"builds", "private"} {
		if err := root.Mkdir(subdir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "private/secret"
	if err := root.WriteFile(secret, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("../private", "builds/link"); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("../private/secret", "builds/leaf"); err != nil {
		t.Fatal(err)
	}

	server := (spool{root: root, prefixes: []string{"builds"}}).routes()
	for _, key := range []string{"builds/link/secret", "builds/link/absent", "builds/leaf"} {
		for _, test := range []struct {
			method string
			status int
		}{
			{http.MethodGet, http.StatusNotFound},
			{http.MethodHead, http.StatusNotFound},
			{http.MethodPut, http.StatusBadRequest},
			{http.MethodDelete, http.StatusNotFound},
		} {
			response := httptest.NewRecorder()
			server.ServeHTTP(response, httptest.NewRequest(test.method, "/files/"+key, strings.NewReader("replacement")))
			if response.Code != test.status {
				t.Errorf("%s %s: got %d, want %d", test.method, key, response.Code, test.status)
			}
		}
	}
	if data, err := root.ReadFile(secret); err != nil || string(data) != "private" {
		t.Fatalf("private file changed: %q, %v", data, err)
	}
}
