package frontdesk

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The Artifacts page: every artifact posted to a person for a task, newest first, one item each with all its versions, from
// task_images and the cards that brought them. Every signed-in member sees all of them, as every member may open every image.
//
// One artifact is a card and every newer card that replaced it (each card one version), or a file posted without a card
// and posted again on the same task under the same name, a trailing number aside ("Fix", "Fix2"; each file one version).

// Artifact is one artifact as the page lists it: its newest version's first file, and every version. The bytes of a file
// come from /task-images/{id}.
type Artifact struct {
	TaskImage
	Task      string `json:"task"`
	TaskTitle string `json:"task_title"`
	Title     string `json:"title"`           // the card's title, or the task's title and the file's label
	Card      string `json:"card,omitempty"`  // the card that posted it
	State     string `json:"state,omitempty"` // an approval's answer: open, approved, changes, replaced, closed, done or backlog
	// Versions, newest first; Versions[0] holds this file.
	Versions []ArtifactVersion `json:"versions"`
}

// ArtifactVersion is one card of an artifact, or one re-posted file; N counts its versions from 1.
type ArtifactVersion struct {
	N       int         `json:"n"`
	At      time.Time   `json:"at"`
	Changes string      `json:"changes,omitempty"` // what the card says changed since the version before
	Card    string      `json:"card,omitempty"`
	State   string      `json:"state,omitempty"`
	Files   []TaskImage `json:"files"` // in the order they were posted
}

// artifactTabs are the page's tabs, in order; an artifact can be in more than one.
var artifactTabs = []string{"all", "approvals", "explainers", "mockups", "pdfs", "media"}

// mockLabel marks an approval file as a mock-up when its card offers no choices.
var mockLabel = regexp.MustCompile(`(?i)variant|mock|ui[ -]?change`)

// repost is the trailing number a re-posted file's name may carry.
var repost = regexp.MustCompile(`\s*v?\d+$`)

// artifactStates turns a card's stored answer into the state the page shows.
var artifactStates = map[string]string{
	"": "open", "approved": "approved", "answered": "approved", "changes": "changes", "replaced": "replaced",
	"cancelled": "closed", "done": "done", "backlogged": "backlog", "resolved": "closed",
}

func inTab(a Artifact, tab string, choices bool) bool {
	switch tab {
	case "approvals":
		return a.Kind == "approval"
	case "explainers":
		return a.Kind == "fyi" && a.Media == "html"
	case "mockups":
		return a.Kind == "approval" && (choices || mockLabel.MatchString(a.Label))
	case "pdfs":
		return a.Media == "pdf"
	case "media":
		return a.Media == "image" || a.Media == "video"
	}
	return true
}

// postedFile is one posted file with what the page needs to group it.
type postedFile struct {
	Artifact
	group   string // the artifact it belongs to
	version string // its card, or the file itself
	pos     int    // its place among its card's files
	changes string
	choices bool
}

// postedFiles is every posted file, newest first, each with its artifact and version.
func (s *store) postedFiles(ctx context.Context) (files []postedFile, err error) {
	err = inTx(ctx, s.db, func(tx *sql.Tx) error {
		posts, err := s.postsRead.read(ctx, tx)
		if err != nil {
			return err
		}
		cardOf := map[string]postLine{}
		for _, p := range posts {
			for _, id := range p.Images {
				cardOf[id] = p
			}
		}
		answers, titles := map[string]string{}, map[string]string{}
		chain := map[string]string{} // a card's chain of replacements, by one card of it
		root := func(ts string) string {
			for chain[ts] != "" && chain[ts] != ts {
				chain[ts] = cmp.Or(chain[chain[ts]], chain[ts]) // halve the path
				ts = chain[ts]
			}
			return ts
		}
		rows, err := tx.QueryContext(ctx, "SELECT ts, title, answer, answered_by FROM cards")
		if err != nil {
			return err
		}
		for rows.Next() {
			var ts, title, answer, by string
			if err := rows.Scan(&ts, &title, &answer, &by); err != nil {
				_ = rows.Close()
				return err
			}
			answers[ts], titles[ts] = answer, title
			if answer == "replaced" && by != "" {
				if a, b := root(ts), root(by); a != b {
					chain[a] = b
				}
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		rows, err = tx.QueryContext(ctx, `SELECT i.id, i.task_id, i.label, i.about, i.kind, i.type, i.at, t.title
			FROM task_images i JOIN tasks t ON t.id = i.task_id ORDER BY i.at DESC, i.rowid DESC`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var f postedFile
			var typ, at string
			if err := rows.Scan(&f.ID, &f.Task, &f.Label, &f.About, &f.Kind, &typ, &at, &f.TaskTitle); err != nil {
				return err
			}
			f.Media = imageTypes[typ]
			// older cards kept a page's picture as a file of its own
			if f.At = storedTime("image "+f.ID, at); f.At.IsZero() || f.Media == "" || strings.HasSuffix(f.Label, " first screen") {
				continue
			}
			f.Title = f.TaskTitle + ": " + f.Label
			f.group = "f\x00" + f.Task + "\x00" + repost.ReplaceAllString(strings.ToLower(strings.TrimSpace(f.Label)), "")
			f.version = f.ID
			if p, ok := cardOf[f.ID]; ok {
				f.Card, f.version, f.changes, f.choices = p.TS, p.TS, strings.TrimSpace(p.Changes), len(p.Choices) > 0
				f.pos = slices.Index(p.Images, f.ID)
				f.group = "c\x00" + root(p.TS)
				if t := titles[p.TS]; t != "" {
					f.Title = t
				}
				if f.Kind == "approval" {
					f.State = artifactStates[answers[p.TS]]
				}
			}
			files = append(files, f)
		}
		return rows.Err()
	})
	return files, err
}

// artifactGroup is one artifact, with whether its newest card offered choices and the text a search looks in.
type artifactGroup struct {
	Artifact
	choices bool
	search  string
}

// groupArtifacts makes one artifact of each group's files, newest first as the files came. The artifact shows its newest
// version's first file.
func groupArtifacts(files []postedFile) []artifactGroup {
	var out []artifactGroup
	index := map[string]int{}
	at := map[string]int{} // each artifact's version, by artifact and version
	byID := map[string]postedFile{}
	for _, f := range files {
		byID[f.ID] = f
		i, ok := index[f.group]
		if !ok {
			i = len(out)
			index[f.group] = i
			out = append(out, artifactGroup{choices: f.choices})
		}
		g := &out[i]
		g.search += "\n" + f.Title + "\n" + f.Label + "\n" + f.Task + "\n" + f.TaskTitle
		if j, ok := at[f.group+"\x00"+f.version]; ok {
			g.Versions[j].Files = append(g.Versions[j].Files, f.TaskImage)
			continue
		}
		at[f.group+"\x00"+f.version] = len(g.Versions)
		g.Versions = append(g.Versions, ArtifactVersion{At: f.At, Changes: f.changes, Card: f.Card, State: f.State, Files: []TaskImage{f.TaskImage}})
	}
	for i := range out {
		g := &out[i]
		for j := range g.Versions {
			v := &g.Versions[j]
			v.N = len(g.Versions) - j
			// in the order the card posted them
			slices.SortStableFunc(v.Files, func(a, b TaskImage) int { return cmp.Compare(byID[a.ID].pos, byID[b.ID].pos) })
		}
		versions := g.Versions
		g.Artifact = byID[versions[0].Files[0].ID].Artifact
		g.Versions = versions
	}
	return out
}

// visibleArtifacts is every artifact the viewer may see, newest first: files of tasks they cannot see are left out first.
func (s *server) visibleArtifacts(r *http.Request, who string) ([]artifactGroup, error) {
	ctx := context.WithoutCancel(r.Context())
	files, err := s.cfg.store.postedFiles(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	files = slices.DeleteFunc(files, func(f postedFile) bool {
		if _, ok := seen[f.Task]; !ok {
			seen[f.Task] = s.seesTask(ctx, who, f.Task)
		}
		return !seen[f.Task]
	})
	return groupArtifacts(files), nil
}

// listArtifacts serves one page of a tab, with every tab's count for the same search.
func (s *server) listArtifacts(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	q := r.URL.Query()
	tab := cmp.Or(q.Get("tab"), "all")
	offset, err1 := strconv.Atoi(cmp.Or(q.Get("offset"), "0"))
	limit, err2 := strconv.Atoi(cmp.Or(q.Get("limit"), "48"))
	if !slices.Contains(artifactTabs, tab) || err1 != nil || err2 != nil || offset < 0 || limit < 1 || limit > 96 || len(q.Get("q")) > 200 {
		fail(w, 400, "tab, offset, limit (1 to 96) or q is invalid")
		return
	}
	all, err := s.visibleArtifacts(r, who)
	if err != nil {
		fail(w, 500, "artifacts unavailable")
		return
	}
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	counts := map[string]int{}
	for _, t := range artifactTabs {
		counts[t] = 0
	}
	items := []Artifact{}
	for _, g := range all {
		if search != "" && !strings.Contains(strings.ToLower(g.search), search) {
			continue
		}
		for _, t := range artifactTabs {
			if inTab(g.Artifact, t, g.choices) {
				counts[t]++
			}
		}
		if inTab(g.Artifact, tab, g.choices) {
			items = append(items, g.Artifact)
		}
	}
	total := len(items)
	start := min(offset, total)
	items = items[start : start+min(limit, total-start)]
	respond(w, 200, map[string]any{"as_of": time.Now().UTC(), "total": total, "counts": counts, "items": items})
}

// getArtifact serves the artifact that holds a file, with all its versions: what a shared link opens.
func (s *server) getArtifact(w http.ResponseWriter, r *http.Request) {
	if s.cfg.store == nil {
		fail(w, 503, "tasks unavailable")
		return
	}
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	id := r.PathValue("id")
	all, err := s.visibleArtifacts(r, who)
	if err != nil {
		fail(w, 500, "artifacts unavailable")
		return
	}
	for _, g := range all {
		for _, v := range g.Versions {
			if slices.ContainsFunc(v.Files, func(f TaskImage) bool { return f.ID == id }) {
				respond(w, 200, map[string]any{"item": g.Artifact})
				return
			}
		}
	}
	fail(w, 404, "no such artifact")
}
