package frontdesk_test

import (
	"encoding/json"
	"testing"

	frontdesk "github.com/browser-use/factory/jobs/frontdesk-service"
)

func TestProductionAlertInvestigationStartsWithIssueLink(t *testing.T) {
	path, body := frontdesk.ExportAlertIssueStart(t, frontdesk.OpenComposition().Registrations)
	var task struct {
		IssueLink string `json:"issue_link"`
		State     string `json:"state"`
	}
	if err := json.Unmarshal(body, &task); err != nil {
		t.Fatalf("start request %q: %v", body, err)
	}
	if path != "/tasks/alert-job" || task.State != "running" || task.IssueLink != "m:9" {
		t.Fatalf("start request %s %s; want running alert-job linked to m:9", path, body)
	}
}
