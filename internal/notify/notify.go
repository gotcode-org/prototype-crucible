// Package notify sends email notifications for job state changes via SMTP.
package notify

import (
	"bytes"
	"fmt"
	"html/template"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.gotunix.net/samples-golang/ansible/internal/config"
)

// Sender sends notification emails via SMTP.
type Sender struct {
	smtpCfg    *config.SMTPConfig
	auth       smtp.Auth
	webURL     string
	reportsDir string
}

// NewSender creates a new Sender. If smtpCfg is nil, the sender is a no-op.
// webURL is the base URL of the web dashboard for links in emails (e.g. "https://runner.example.com").
// reportsDir is the directory where HTML reports are stored, used to check if a job report exists.
func NewSender(smtpCfg *config.SMTPConfig, webURL, reportsDir string) *Sender {
	s := &Sender{
		smtpCfg:    smtpCfg,
		webURL:     strings.TrimRight(webURL, "/"),
		reportsDir: reportsDir,
	}
	if smtpCfg != nil && smtpCfg.User != "" {
		s.auth = smtp.PlainAuth("", smtpCfg.User, smtpCfg.Password, smtpCfg.Host)
	}
	return s
}

func (s *Sender) runURL(runID, jobName string) string {
	if s.webURL == "" {
		return ""
	}
	u := s.webURL + "/runs/" + url.PathEscape(runID)
	if jobName != "" {
		safeID := strings.NewReplacer(
			" ", "_", ".", "_", "/", "_", "\\", "_", ":", "_",
		).Replace(jobName)
		u += "#job-row-" + safeID
	}
	return u
}

func (s *Sender) logsURL(runID, jobName string) string {
	if s.webURL == "" || jobName == "" {
		return ""
	}
	return s.webURL + "/runs/" + url.PathEscape(runID) + "/logs/" + url.PathEscape(jobName)
}

func (s *Sender) reportURL(runID, jobName string) string {
	if s.webURL == "" || s.reportsDir == "" || jobName == "" {
		return ""
	}
	shard := ""
	if len(runID) >= 4 {
		shard = runID[0:2] + "/" + runID[2:4]
	}
	jobSlug := strings.ReplaceAll(jobName, " ", "_")
	filename := fmt.Sprintf("%s_%s.html", runID, jobSlug)
	diskPath := filepath.Join(s.reportsDir, shard, filename)
	info, err := os.Stat(diskPath)
	if err != nil || info.IsDir() {
		return ""
	}
	if shard != "" {
		return s.webURL + "/reports/" + shard + "/" + url.PathEscape(filename)
	}
	return s.webURL + "/reports/" + url.PathEscape(filename)
}

type notificationData struct {
	Emoji        string
	Color        string
	Title        string
	RunID        string
	TaskName     string
	JobName      string
	GroupName    string
	Status       string
	Duration     string
	Timestamp    string
	WebURL       string
	HasWebURL    bool
	LogsURL      string
	HasLogsURL   bool
	ReportURL    string
	HasReportURL bool
}

var emailTmpl = template.Must(template.New("email").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<!--[if mso]><noscript><xml><o:OfficeDocumentSettings><o:PixelsPerInch>96</o:PixelsPerInch></o:OfficeDocumentSettings></xml></noscript><![endif]-->
<style>
@media only screen and (max-width:600px){.container{width:100% !important}.content{padding:16px !important}.header,.footer{padding:16px !important}}
</style>
</head>
<body style="margin:0;padding:0;background:#09090b;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#f4f4f5">
<table width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#09090b">
<tr><td align="center" style="padding:24px 16px">
  <table class="container" width="600" cellpadding="0" cellspacing="0" border="0" bgcolor="#18181b" style="border:1px solid #27272a">

    <!-- Header -->
    <tr><td class="header" bgcolor="#111114" style="padding:20px 28px;border-bottom:1px solid #27272a">
      <table width="100%" cellpadding="0" cellspacing="0" border="0">
        <tr>
          <td width="38" valign="middle">
            <table cellpadding="0" cellspacing="0" border="0"><tr>
              <td align="center" valign="middle" width="32" height="32" bgcolor="#064e3b" style="border:1px solid #10b981;color:#34d399;font-family:Menlo,Consolas,monospace;font-size:13px;font-weight:700;line-height:32px">&gt;_</td>
            </tr></table>
          </td>
          <td valign="middle" style="padding-left:10px">
            <div style="font-size:15px;font-weight:700;letter-spacing:1px;color:#ffffff;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif">CRUCIBLE</div>
            <div style="font-size:10px;color:#34d399;font-family:Menlo,Consolas,monospace;letter-spacing:1px;text-transform:uppercase;margin-top:2px">AUTOMATION PLATFORM</div>
          </td>
          {{if .Status}}
          <td align="right" valign="middle">
            <table cellpadding="0" cellspacing="0" border="0"><tr>
              <td bgcolor="{{.Color}}" style="padding:4px 10px;font-family:Menlo,Consolas,monospace;font-size:11px;font-weight:700;color:#ffffff;text-transform:uppercase;letter-spacing:1px">{{.Status}}</td>
            </tr></table>
          </td>
          {{end}}
        </tr>
      </table>
    </td></tr>

    <!-- Body -->
    <tr><td bgcolor="#18181b" class="content" style="padding:28px">

      <h2 style="margin:0 0 20px 0;font-size:18px;font-weight:700;color:#ffffff;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif">{{.Title}}</h2>

      <table width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid #27272a">
        {{if .TaskName}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Task</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#f4f4f5;font-size:13px;font-weight:600;border-bottom:1px solid #27272a">{{.TaskName}}</td></tr>{{end}}
        {{if .JobName}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Job</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#f4f4f5;font-size:13px;font-weight:600;border-bottom:1px solid #27272a">{{.JobName}}</td></tr>{{end}}
        {{if .GroupName}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Group</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#a1a1aa;font-size:12px;text-transform:uppercase;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">{{.GroupName}}</td></tr>{{end}}
        {{if .Status}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Status</td>
            <td bgcolor="#18181b" style="padding:10px 14px;font-size:12px;border-bottom:1px solid #27272a"><table cellpadding="0" cellspacing="0" border="0"><tr><td bgcolor="{{.Color}}" style="padding:2px 8px;font-family:Menlo,Consolas,monospace;font-weight:700;font-size:11px;color:#ffffff;text-transform:uppercase;line-height:16px">{{.Status}}</td></tr></table></td></tr>{{end}}
        {{if .Duration}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Duration</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#e4e4e7;font-size:13px;border-bottom:1px solid #27272a;font-family:Menlo,Consolas,monospace">{{.Duration}}</td></tr>{{end}}
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace;border-bottom:1px solid #27272a">Run ID</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#34d399;font-size:12px;border-bottom:1px solid #27272a;font-family:Menlo,Consolas,monospace">{{.RunID}}</td></tr>
        <tr><td bgcolor="#111114" width="96" style="padding:10px 14px;color:#a1a1aa;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:1px;font-family:Menlo,Consolas,monospace">Time</td>
            <td bgcolor="#18181b" style="padding:10px 14px;color:#a1a1aa;font-size:12px;font-family:Menlo,Consolas,monospace">{{.Timestamp}}</td></tr>
      </table>

      {{if .HasWebURL}}
      <table width="100%" cellpadding="0" cellspacing="0" border="0"><tr><td align="left" style="padding-top:24px">
        <table cellpadding="0" cellspacing="0" border="0"><tr>
          <td bgcolor="#064e3b" style="padding:9px 18px;border:1px solid #10b981;text-align:center"><a href="{{.WebURL}}" style="color:#34d399;text-decoration:none;font-size:12px;font-weight:600;font-family:Menlo,Consolas,monospace">View in Dashboard &rarr;</a></td>
          {{if .HasLogsURL}}
          <td width="10"></td>
          <td bgcolor="#27272a" style="padding:9px 18px;border:1px solid #3f3f46;text-align:center"><a href="{{.LogsURL}}" style="color:#f4f4f5;text-decoration:none;font-size:12px;font-weight:600;font-family:Menlo,Consolas,monospace">&gt;_ View Logs</a></td>
          {{end}}
          {{if .HasReportURL}}
          <td width="10"></td>
          <td bgcolor="#3b0764" style="padding:9px 18px;border:1px solid #9333ea;text-align:center"><a href="{{.ReportURL}}" style="color:#d8b4fe;text-decoration:none;font-size:12px;font-weight:600;font-family:Menlo,Consolas,monospace">View Report &rarr;</a></td>
          {{end}}
        </tr></table>
      </td></tr></table>
      {{end}}

    </td></tr>

    <!-- Footer -->
    <tr><td class="footer" align="center" bgcolor="#111114" style="padding:16px 28px;border-top:1px solid #27272a;mso-line-height-rule:exactly">
      <p style="margin:0;font-size:11px;color:#71717a;font-family:Menlo,Consolas,monospace;mso-line-height-rule:exactly">Crucible Automation Platform</p>
    </td></tr>

  </table>
</td></tr>
</table>
</body>
</html>`))

func (s *Sender) buildNotification(emoji, color, title, runID, taskName, jobName, groupName, status, duration, timestamp string) (string, string) {
	u := s.runURL(runID, jobName)
	logsU := s.logsURL(runID, jobName)
	reportU := s.reportURL(runID, jobName)

	plain := fmt.Sprintf("%s\n\n  Run ID:   %s", title, runID)
	if taskName != "" {
		plain += fmt.Sprintf("\n  Task:     %s", taskName)
	}
	if jobName != "" {
		plain += fmt.Sprintf("\n  Job:      %s", jobName)
	}
	if groupName != "" {
		plain += fmt.Sprintf("\n  Group:    %s", groupName)
	}
	if status != "" {
		plain += fmt.Sprintf("\n  Status:   %s", status)
	}
	if duration != "" {
		plain += fmt.Sprintf("\n  Duration: %s", duration)
	}
	plain += fmt.Sprintf("\n  Time:     %s", timestamp)
	if u != "" {
		plain += fmt.Sprintf("\n  Dashboard: %s", u)
	}
	if logsU != "" {
		plain += fmt.Sprintf("\n  Logs:      %s", logsU)
	}
	if reportU != "" {
		plain += fmt.Sprintf("\n  Report:    %s", reportU)
	}

	var buf bytes.Buffer
	emailTmpl.Execute(&buf, notificationData{
		Emoji:        emoji,
		Color:        color,
		Title:        title,
		RunID:        runID,
		TaskName:     taskName,
		JobName:      jobName,
		GroupName:    groupName,
		Status:       status,
		Duration:     duration,
		Timestamp:    timestamp,
		WebURL:       u,
		HasWebURL:    u != "",
		LogsURL:      logsU,
		HasLogsURL:   logsU != "",
		ReportURL:    reportU,
		HasReportURL: reportU != "",
	})
	return plain, buf.String()
}

// SendRunStarted sends a notification that a task run has started.
func (s *Sender) SendRunStarted(runID, taskName, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	subject := fmt.Sprintf("[Crucible] RUNNING: %s", taskName)
	plain, html := s.buildNotification("🔵", "#0891b2", fmt.Sprintf("Run started: %s", taskName),
		runID, taskName, "", "", "running", "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendRunFinished sends a notification that a task run has finished.
func (s *Sender) SendRunFinished(runID, taskName, status, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	var emoji, color, label string
	if status == "failed" || status == "cancelled" {
		emoji, color, label = "🔴", "#e11d48", "FAILED"
	} else {
		emoji, color, label = "🟢", "#059669", "SUCCESS"
	}
	subject := fmt.Sprintf("[Crucible] %s: %s", label, taskName)
	plain, html := s.buildNotification(emoji, color, fmt.Sprintf("Run %s: %s", label, taskName),
		runID, taskName, "", "", status, "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobStarted sends a notification that a job has started running.
func (s *Sender) SendJobStarted(runID, jobName, groupName, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	subject := fmt.Sprintf("[Crucible] RUNNING: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🔵", "#0891b2", fmt.Sprintf("Job started: %s", jobName),
		runID, "", jobName, groupName, "running", "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobSuccess sends a notification that a job completed successfully.
func (s *Sender) SendJobSuccess(runID, jobName, groupName string, durationMs int64, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	duration := fmt.Sprintf("%dms", durationMs)
	subject := fmt.Sprintf("[Crucible] SUCCESS: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🟢", "#059669", fmt.Sprintf("Job succeeded: %s", jobName),
		runID, "", jobName, groupName, "Success", duration, time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobFailed sends a notification that a job has failed.
func (s *Sender) SendJobFailed(runID, jobName, groupName string, durationMs int64, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	duration := fmt.Sprintf("%dms", durationMs)
	subject := fmt.Sprintf("[Crucible] FAILED: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🔴", "#e11d48", fmt.Sprintf("Job failed: %s", jobName),
		runID, "", jobName, groupName, "Failed", duration, time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

func parseRecipients(to string) []string {
	parts := strings.FieldsFunc(to, func(r rune) bool {
		return r == ',' || r == ';'
	})
	var recipients []string
	for _, p := range parts {
		addr := strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(p))
		if addr != "" {
			recipients = append(recipients, addr)
		}
	}
	return recipients
}

func (s *Sender) send(to, subject, plainBody, htmlBody string) error {
	recipients := parseRecipients(to)
	if len(recipients) == 0 {
		return nil
	}

	addr := fmt.Sprintf("%s:%d", s.smtpCfg.Host, s.smtpCfg.Port)

	mailFrom := s.smtpCfg.User
	if mailFrom == "" && s.smtpCfg.From != "" {
		if addr, err := mail.ParseAddress(s.smtpCfg.From); err == nil {
			mailFrom = addr.Address
		}
	}
	if mailFrom == "" {
		mailFrom = "noreply@" + s.smtpCfg.Host
	}

	fromHeader := s.smtpCfg.From
	if fromHeader == "" {
		if s.smtpCfg.User != "" {
			fromHeader = s.smtpCfg.User
		} else {
			fromHeader = mailFrom
		}
	}

	toHeader := strings.Join(recipients, ", ")
	boundary := "go-runner-boundary-01"
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n"+
		"--%s\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n%s\r\n"+
		"--%s\r\nContent-Type: text/html; charset=\"utf-8\"\r\n\r\n%s\r\n"+
		"--%s--",
		fromHeader, toHeader, subject, boundary,
		boundary, plainBody,
		boundary, htmlBody,
		boundary)
	return smtp.SendMail(addr, s.auth, mailFrom, recipients, []byte(msg))
}

// Disabled returns true if the sender is a no-op (no SMTP config).
func (s *Sender) Disabled() bool {
	return s.smtpCfg == nil
}

// BuildNotificationMap builds a map of per-job notification configs.
// Only jobs with an explicit notifications block at the job or task level are included.
// Top-level notifications control run-level events (start/finish), not per-job events.
func BuildNotificationMap(cfg *config.TaskConfig) map[string]config.ResolvedNotification {
	m := make(map[string]config.ResolvedNotification)
	for _, jc := range cfg.Jobs {
		if jc.Cluster != "" {
			for _, t := range jc.Tasks {
				if t.Notifications == nil && jc.Notifications == nil {
					continue
				}
				nc := config.ResolveNotification(t.Notifications, jc.Notifications, cfg.Notifications)
				if nc.Email == "" {
					continue
				}
				key := jc.Cluster + "/" + t.Name
				m[key] = nc
			}
		} else {
			if jc.Notifications == nil {
				continue
			}
			nc := config.ResolveNotification(jc.Notifications, nil, cfg.Notifications)
			if nc.Email == "" {
				continue
			}
			key := "standalone/" + jc.Name
			m[key] = nc
		}
	}
	return m
}

// EmailForJob looks up the resolved notification for a job in the map.
// key is "groupName/jobName".
func EmailForJob(m map[string]config.ResolvedNotification, key string) (config.ResolvedNotification, bool) {
	nc, ok := m[key]
	return nc, ok
}

// JoinGroupJob builds the lookup key "groupName/jobName".
func JoinGroupJob(groupName, jobName string) string {
	return groupName + "/" + jobName
}

// SplitGroupJob splits a key back into group and job names.
func SplitGroupJob(key string) (string, string) {
	idx := strings.IndexByte(key, '/')
	if idx == -1 {
		return "", key
	}
	return key[:idx], key[idx+1:]
}
