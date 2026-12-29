package notify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"git.gotunix.net/samples-golang/ansible/internal/config"
)

func TestBuildNotificationLinks(t *testing.T) {
	reportsDir := t.TempDir()
	runID := "abcd1234-5678-90ef-ghij-klmnopqrstuv"
	jobName := "patch node 1"

	sender := NewSender(&config.SMTPConfig{Host: "localhost", Port: 25}, "https://runner.example.com/", reportsDir)

	t.Run("task notification without report file", func(t *testing.T) {
		plain, html := sender.buildNotification("🟢", "#22c55e", "Job succeeded", runID, "", jobName, "az-1", "Success", "100ms", "2026-12-29T14:00:00Z")

		wantDash := "https://runner.example.com/runs/" + runID + "#job-row-patch_node_1"
		wantLogs := "https://runner.example.com/runs/" + runID + "/logs/patch%20node%201"

		if !strings.Contains(plain, wantDash) || !strings.Contains(html, wantDash) {
			t.Errorf("expected dashboard link %q in plain and html", wantDash)
		}
		if !strings.Contains(plain, wantLogs) || !strings.Contains(html, wantLogs) {
			t.Errorf("expected logs link %q in plain and html", wantLogs)
		}
		if strings.Contains(plain, "Report:") || strings.Contains(html, "View Report") {
			t.Errorf("did not expect report link when report file does not exist")
		}
	})

	t.Run("task notification with report file", func(t *testing.T) {
		shardDir := filepath.Join(reportsDir, "ab", "cd")
		if err := os.MkdirAll(shardDir, 0755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		reportFile := filepath.Join(shardDir, runID+"_patch_node_1.html")
		if err := os.WriteFile(reportFile, []byte("<html>ok</html>"), 0644); err != nil {
			t.Fatalf("write report: %v", err)
		}

		plain, html := sender.buildNotification("🟢", "#22c55e", "Job succeeded", runID, "", jobName, "az-1", "Success", "100ms", "2026-12-29T14:00:00Z")

		wantReport := "https://runner.example.com/reports/ab/cd/" + runID + "_patch_node_1.html"
		if !strings.Contains(plain, wantReport) || !strings.Contains(html, wantReport) {
			t.Errorf("expected report link %q in plain and html", wantReport)
		}
	})

	t.Run("run-level notification omits logs and report", func(t *testing.T) {
		plain, html := sender.buildNotification("🟢", "#22c55e", "Run SUCCESS", runID, "My Pipeline", "", "", "success", "", "2026-12-29T14:00:00Z")

		wantDash := "https://runner.example.com/runs/" + runID
		if !strings.Contains(plain, wantDash) || !strings.Contains(html, wantDash) {
			t.Errorf("expected dashboard link %q", wantDash)
		}
		if strings.Contains(plain, "Logs:") || strings.Contains(html, "View Logs") {
			t.Errorf("did not expect logs link on run-level notification")
		}
		if strings.Contains(plain, "Report:") || strings.Contains(html, "View Report") {
			t.Errorf("did not expect report link on run-level notification")
		}
	})
}

func TestBuildNotificationMapStandaloneOverride(t *testing.T) {
	raw := `
name: "Non Production Patching"
notifications:
  email: "justin.ovens@flightsafety.com"
  on_start: true
  on_success: true
  on_failure: true
jobs:
  - name: Update non-prod database servers
    command: "echo hi"
    notifications:
      email: "justin.ovens@flightsafety.com"
      on_start: false
      on_success: true
      on_failure: true
`
	var cfg config.TaskConfig
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	m := BuildNotificationMap(&cfg)
	nc, ok := EmailForJob(m, JoinGroupJob("standalone", "Update non-prod database servers"))
	if !ok {
		t.Fatalf("expected notification entry for standalone job")
	}
	if nc.OnStart {
		t.Errorf("expected OnStart=false, got true")
	}
	if !nc.OnSuccess || !nc.OnFailure {
		t.Errorf("expected OnSuccess=true and OnFailure=true, got %+v", nc)
	}
}

func TestParseRecipients(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"a@example.com", []string{"a@example.com"}},
		{"a@example.com, b@example.com", []string{"a@example.com", "b@example.com"}},
		{" a@example.com ; b@example.com , ", []string{"a@example.com", "b@example.com"}},
		{"", nil},
	}
	for _, tc := range tests {
		got := parseRecipients(tc.input)
		if len(got) != len(tc.want) {
			t.Errorf("parseRecipients(%q) = %v, want %v", tc.input, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("parseRecipients(%q)[%d] = %q, want %q", tc.input, i, got[i], tc.want[i])
			}
		}
	}
}
