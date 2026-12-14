package frontdesk

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// reportFileID is a task file's id as a report line names it (desklines.go reportFiles).
var reportFileID = regexp.MustCompile(`^[\w-][\w.-]{0,63}$`)

// attachLinked fills in stored metadata for reply links and drops links to unavailable files.
func (s *server) attachLinked(ctx context.Context, items []Item) {
	known := map[string]LinkedFile{}
	for i := range items {
		if items[i].Role != "front-desk" {
			continue
		}
		var files []LinkedFile
		for _, ref := range items[i].Linked {
			file, ok := known[ref.ID]
			if !ok {
				var typ string
				file.ID = ref.ID
				if err := s.cfg.store.db.QueryRowContext(ctx, "SELECT label, about, type FROM task_images WHERE id = ?", ref.ID).Scan(&file.Label, &file.About, &typ); err == nil {
					file.Media = imageTypes[typ]
				}
				known[ref.ID] = file
			}
			if file.Media != "" {
				files = append(files, file)
			}
		}
		items[i].Linked = files
	}
}

// chatFile serves an image or video named in a reply or report in the viewer's own conversation.
func (s *server) chatFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !reportFileID.MatchString(id) {
		fail(w, 404, "no such file")
		return
	}
	if !s.deskNames(w, r, func(it Item) bool {
		return slices.Contains(reportFileIDs(it), id) || it.Role == "front-desk" && slices.ContainsFunc(it.Linked, func(file LinkedFile) bool { return file.ID == id })
	}) {
		return
	}
	typ, ok := s.cfg.store.imageType(context.WithoutCancel(r.Context()), id)
	shown := strings.HasPrefix(typ, "image/") || strings.HasPrefix(typ, "video/") // the apps show only these
	if !ok || !shown || !serveFile(w, r, s.cfg.store.blobs, imageKey(id), typ) {
		fail(w, 404, "no such file")
	}
}

// reportFileIDs are the files a report line names: "report posted · <task> · <title> · <id>/<media> ...".
func reportFileIDs(it Item) []string {
	if it.Sender != deskLinesSender {
		return nil
	}
	header, _, _ := strings.Cut(it.Text, "\n")
	parts := strings.Split(header, " · ")
	if len(parts) < 4 || parts[0] != "report posted" {
		return nil
	}
	var ids []string
	for file := range strings.FieldsSeq(parts[len(parts)-1]) {
		if id, _, ok := strings.Cut(file, "/"); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// deskNames is whether an item of the viewer's own conversation names the file; otherwise it has answered 404.
func (s *server) deskNames(w http.ResponseWriter, r *http.Request, names func(Item) bool) bool {
	if s.cfg.store == nil {
		fail(w, 404, "no such file")
		return false
	}
	x, ok := s.resolveDesk(w, factoryViewer(r), "")
	if !ok {
		return false
	}
	if x.exists {
		items, _, _ := s.itemsPending(context.WithoutCancel(r.Context()), x, true, true)
		if slices.ContainsFunc(items, names) {
			return true
		}
	}
	fail(w, 404, "no such file")
	return false
}
