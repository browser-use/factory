package frontdesk

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// artifactLinkBase is the production dashboard link prefix for stored task files.
var artifactLinkBase = frontDeskPage + "/artifacts?a="

// put stores the command's files on the named task and prints their links in order.
func (a *asker) put(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("put", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	task := flags.String("task", "", "task id")
	label := flags.String("label", "", "file label")
	about := flags.String("about", "", "file description")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*task) == "" || flags.NArg() == 0 {
		return errors.New("usage: frontdesk-service put --task <id> [--label <title>] [--about <description>] <file> [more files]")
	}
	if strings.TrimSpace(*about) == "" {
		for _, path := range flags.Args() {
			if strings.HasPrefix(fileTypes[strings.ToLower(filepath.Ext(path))], "video/") {
				return errors.New("a video needs --about: one or two plain sentences saying what it shows")
			}
		}
	}
	for _, path := range flags.Args() {
		if err := a.putFile(ctx, *task, *label, *about, path); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// putFile prepares a local file for upload, rasterizing SVG drawings first.
func (a *asker) putFile(ctx context.Context, task, label, about, path string) error {
	ext := strings.ToLower(filepath.Ext(path))
	typ := fileTypes[ext]
	if typ == "" && ext != ".svg" {
		return errors.New("not a kept file type")
	}
	data, err := readMediaInput(path, maxFile)
	if err != nil {
		return err
	}
	if ext == ".svg" && len(data) <= maxFile {
		data, err = pngOfSVG(ctx, data)
		if err != nil {
			return err
		}
		typ = "image/png"
	}
	if label == "" {
		label = filepath.Base(path)
	}
	return a.putArtifact(ctx, task, label, about, typ, data)
}

// putArtifact stores prepared bytes as a task file and prints the saved file's link.
func (a *asker) putArtifact(ctx context.Context, task, label, about, typ string, data []byte) error {
	if len(data) > maxFile {
		return fmt.Errorf("file is over %d MiB", maxFile>>20)
	}
	id, _, err := a.uploadTaskFile(ctx, task, label, about, "fyi", typ, bytes.NewReader(data))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(a.out, artifactLinkBase+id)
	return err
}
