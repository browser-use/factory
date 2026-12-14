package frontdesk

import "net/http"

// reportLink is where an --fyi report sits, from the id `ask --fyi` printed: its task and its line in the desk chat. A
// factory?card=<id> link names that id like a card's, so the page asks here when no card has it and opens the report
// in its thread. Read only; a report on a desk the viewer may not read is no report. GET /reports/{ts}.
func (s *server) reportLink(w http.ResponseWriter, r *http.Request) {
	who, ok := viewer(r)
	if !ok {
		fail(w, 400, "as must be a login")
		return
	}
	ts := r.PathValue("ts")
	if !slackTS.MatchString(ts) {
		fail(w, 404, "no such report")
		return
	}
	// tellReport saves the report under this id, the same on every retry
	line, desk, found := s.findMessage(r.Context(), fixedID("desk-line-report-"+ts))
	m := deskLineTask.FindStringSubmatch(line.Text)
	if !found || line.Sender != deskLinesSender || m == nil || !s.desks.mayRead(who, desk) {
		fail(w, 404, "no such report")
		return
	}
	respond(w, 200, map[string]string{"task": m[1], "id": line.ID, "desk": desk})
}
