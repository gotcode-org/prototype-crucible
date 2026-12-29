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
<body style="margin:0;padding:0;background:#f4f4f4;font-family:Arial,sans-serif">
<table width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f4f4f4">
<tr><td align="center" style="padding:20px 16px">
  <table class="container" width="600" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff">

    <!-- Header -->
    <tr><td align="center" bgcolor="#1a365d" style="padding:24px 32px">
      <h1 style="margin:0;font-size:36px;color:#ffffff;font-family:Arial,sans-serif;line-height:1">⚙</h1>
      <p style="margin:4px 0 0 0;font-size:12px;color:#a0c4e8;font-family:Arial,sans-serif;text-transform:uppercase;letter-spacing:2px">go-runner</p>
    </td></tr>

    <!-- Body -->
    <tr><td bgcolor="#ffffff" class="content" style="padding:32px">

      <h2 style="margin:0 0 20px 0;font-size:18px;color:#1a365d;font-family:Arial,sans-serif">{{.Title}}</h2>

      <table width="100%" cellpadding="0" cellspacing="0" border="0">
        {{if .TaskName}}
        <tr><td bgcolor="#edf2f7" width="80" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Task</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0">{{.TaskName}}</td></tr>{{end}}
        {{if .JobName}}
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Job</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0">{{.JobName}}</td></tr>{{end}}
        {{if .GroupName}}
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Group</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0">{{.GroupName}}</td></tr>{{end}}
        {{if .Status}}
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Status</td>
            <td style="padding:8px 12px;font-size:14px;border-bottom:1px solid #cbd5e0"><table cellpadding="0" cellspacing="0" border="0"><tr><td bgcolor="{{.Color}}" style="padding:2px 10px;font-weight:600;font-size:12px;color:#ffffff;line-height:16px">{{.Status}}</td></tr></table></td></tr>{{end}}
        {{if .Duration}}
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Duration</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0;font-family:Menlo,Consolas,monospace">{{.Duration}}</td></tr>{{end}}
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Run ID</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0;font-family:Menlo,Consolas,monospace">{{.RunID}}</td></tr>
        <tr><td bgcolor="#edf2f7" style="padding:8px 12px;color:#1a365d;font-size:14px;font-weight:600;border-bottom:1px solid #cbd5e0">Time</td>
            <td style="padding:8px 12px;color:#2d3748;font-size:14px;border-bottom:1px solid #cbd5e0">{{.Timestamp}}</td></tr>
      </table>

      {{if .HasWebURL}}
      <table width="100%" cellpadding="0" cellspacing="0" border="0"><tr><td align="center" style="padding-top:24px">
        <table cellpadding="0" cellspacing="0" border="0"><tr>
          <td bgcolor="#1a365d" style="padding:10px 20px;text-align:center"><a href="{{.WebURL}}" style="color:#ffffff;text-decoration:none;font-size:13px;font-weight:600;font-family:Arial,sans-serif">View in Dashboard</a></td>
          {{if .HasLogsURL}}
          <td width="10"></td>
          <td bgcolor="#047857" style="padding:10px 20px;text-align:center"><a href="{{.LogsURL}}" style="color:#ffffff;text-decoration:none;font-size:13px;font-weight:600;font-family:Arial,sans-serif">View Logs</a></td>
          {{end}}
          {{if .HasReportURL}}
          <td width="10"></td>
          <td bgcolor="#553c9a" style="padding:10px 20px;text-align:center"><a href="{{.ReportURL}}" style="color:#ffffff;text-decoration:none;font-size:13px;font-weight:600;font-family:Arial,sans-serif">View Report</a></td>
          {{end}}
        </tr></table>
      </td></tr></table>
      {{end}}

    </td></tr>

    <!-- Footer -->
    <tr><td align="center" bgcolor="#1a365d" style="padding:20px 32px;mso-line-height-rule:exactly">
      <p style="margin:0;font-size:12px;color:#7eb8da;font-family:Arial,sans-serif;mso-line-height-rule:exactly">go-runner Automation Platform</p>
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
	subject := fmt.Sprintf("[go-runner] RUNNING: %s", taskName)
	plain, html := s.buildNotification("🔵", "#3b82f6", fmt.Sprintf("Run started: %s", taskName),
		runID, taskName, "", "", "", "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendRunFinished sends a notification that a task run has finished.
func (s *Sender) SendRunFinished(runID, taskName, status, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	var emoji, color, label string
	if status == "failed" || status == "cancelled" {
		emoji, color, label = "🔴", "#ef4444", "FAILED"
	} else {
		emoji, color, label = "🟢", "#22c55e", "SUCCESS"
	}
	subject := fmt.Sprintf("[go-runner] %s: %s", label, taskName)
	plain, html := s.buildNotification(emoji, color, fmt.Sprintf("Run %s: %s", label, taskName),
		runID, taskName, "", "", status, "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobStarted sends a notification that a job has started running.
func (s *Sender) SendJobStarted(runID, jobName, groupName, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	subject := fmt.Sprintf("[go-runner] RUNNING: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🔵", "#3b82f6", fmt.Sprintf("Job started: %s", jobName),
		runID, "", jobName, groupName, "", "", time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobSuccess sends a notification that a job completed successfully.
func (s *Sender) SendJobSuccess(runID, jobName, groupName string, durationMs int64, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	duration := fmt.Sprintf("%dms", durationMs)
	subject := fmt.Sprintf("[go-runner] SUCCESS: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🟢", "#22c55e", fmt.Sprintf("Job succeeded: %s", jobName),
		runID, "", jobName, groupName, "Success", duration, time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

// SendJobFailed sends a notification that a job has failed.
func (s *Sender) SendJobFailed(runID, jobName, groupName string, durationMs int64, email string) error {
	if s.smtpCfg == nil || email == "" {
		return nil
	}
	duration := fmt.Sprintf("%dms", durationMs)
	subject := fmt.Sprintf("[go-runner] FAILED: %s in %s", jobName, groupName)
	plain, html := s.buildNotification("🔴", "#ef4444", fmt.Sprintf("Job failed: %s", jobName),
		runID, "", jobName, groupName, "Failed", duration, time.Now().Format(time.RFC3339))
	return s.send(email, subject, plain, html)
}

func (s *Sender) send(to, subject, plainBody, htmlBody string) error {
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

	boundary := "go-runner-boundary-01"
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n"+
		"--%s\r\nContent-Type: text/plain; charset=\"utf-8\"\r\n\r\n%s\r\n"+
		"--%s\r\nContent-Type: text/html; charset=\"utf-8\"\r\n\r\n%s\r\n"+
		"--%s--",
		fromHeader, to, subject, boundary,
		boundary, plainBody,
		boundary, htmlBody,
		boundary)
	return smtp.SendMail(addr, s.auth, mailFrom, []string{to}, []byte(msg))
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
