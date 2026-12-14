package slack

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/browser-use/factory/jobs/frontdesk-service/factory"
	"github.com/browser-use/factory/jobs/frontdesk-service/lib/jsonl"
)

type testStateHost struct {
	factory.Host
	dir, jobs string
}

func (h testStateHost) path(name string) string {
	if h.dir == "" {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".local", "state", "slack", name)
	}
	return filepath.Join(h.dir, name)
}
func (h testStateHost) ReadState(_ context.Context, n string) ([]byte, error) {
	return os.ReadFile(h.path(n))
}
func (h testStateHost) ReadStateTail(_ context.Context, n string, max int64) ([]byte, error) {
	f, e := os.OpenFile(h.path(n), os.O_RDWR|os.O_APPEND, 0)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	off := max64(info.Size()-max, 0)
	b := make([]byte, info.Size()-off)
	if _, e = f.ReadAt(b, off); e != nil && !errors.Is(e, io.EOF) {
		return nil, e
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		if _, e = f.WriteString("\n"); e != nil {
			return nil, e
		}
	}
	return b, nil
}
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func (h testStateHost) WriteState(_ context.Context, n string, b []byte) error {
	p := h.path(n)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	if e := os.WriteFile(p+".tmp", b, 0600); e != nil {
		return e
	}
	return os.Rename(p+".tmp", p)
}
func (h testStateHost) AppendState(_ context.Context, n string, v any) error {
	return jsonl.Append(h.path(n), v)
}
func (h testStateHost) RemoveState(_ context.Context, n string) error { return os.Remove(h.path(n)) }
func (h testStateHost) SessionName(_ context.Context, id string) (string, error) {
	raw, e := os.ReadFile(filepath.Join(h.jobs, id, "state.json"))
	if e != nil {
		return "", e
	}
	var s struct {
		Name string `json:"name"`
	}
	e = json.Unmarshal(raw, &s)
	return s.Name, e
}

func TestStateAccessUsesHost(t *testing.T) {
	for _, name := range []string{"slack_feed.go", "slack_log.go", "slack_bot_dm.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if pkg.Name == "os" && slices.Contains([]string{"ReadFile", "OpenFile", "Open", "WriteFile", "Rename", "Remove", "MkdirAll"}, sel.Sel.Name) || pkg.Name == "jsonl" && sel.Sel.Name == "Append" {
				t.Errorf("%s contains direct %s.%s", name, pkg.Name, sel.Sel.Name)
			}
			return true
		})
	}
}
