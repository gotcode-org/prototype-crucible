package config

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// SMTPConfig holds SMTP server connection details for email notifications.
type SMTPConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	From     string `yaml:"from"`
}

// ServerConfig holds configuration for go-runner-server.
type ServerConfig struct {
	GRPCAddr   string      `yaml:"grpc_addr"`   // e.g. ":50051"
	HTTPAddr   string      `yaml:"http_addr"`   // health check, e.g. ":8080"
	DBPath     string      `yaml:"db_path"`     // SQLite file path
	LogLevel   string      `yaml:"log_level"`   // debug | info | warn | error
	ConfigsDir string      `yaml:"configs_dir"` // default dir to look for task YAML files
	ReportsDir string      `yaml:"reports_dir"` // Directory to store HTML reports
	WebURL     string      `yaml:"web_url"`     // Web dashboard base URL for notification links (e.g. https://runner.example.com)
	SMTP       *SMTPConfig `yaml:"smtp,omitempty"`
}

// WebConfig holds configuration for go-runner-web.
type WebConfig struct {
	HTTPAddr   string `yaml:"http_addr"`   // e.g. ":3000"
	ServerAddr string `yaml:"server_addr"` // gRPC server address
	ReportsDir string `yaml:"reports_dir"` // Directory to serve HTML reports from
	TLS        bool   `yaml:"tls"`
	CertFile   string `yaml:"cert_file"`
	KeyFile    string `yaml:"key_file"`
}

// CLIConfig holds the CLI's persisted config (~/.go-runner/config.yaml).
type CLIConfig struct {
	Server string `yaml:"server"` // gRPC address
	Token  string `yaml:"token"`  // API bearer token
	TLS    bool   `yaml:"tls"`
	CACert string `yaml:"ca_cert"` // path to CA cert if TLS is enabled
}

// ScheduleConfig defines an optional schedule embedded in a task config YAML.
type ScheduleConfig struct {
	Name string `yaml:"name"` // optional; falls back to task name
	Cron string `yaml:"cron"` // recurring cron expression, exclusive with At
	At   string `yaml:"at"`   // one-time timestamp "2006-01-02 15:04", exclusive with Cron
}

// NotificationConfig defines email notification preferences for a task pipeline.
// Email is the recipient; OnStart/OnSuccess/OnFailure control which events trigger mail.
// A nil NotificationConfig or empty Email means no notifications.
type NotificationConfig struct {
	Email     string      `yaml:"email"`
	OnStart   interface{} `yaml:"on_start"`
	OnSuccess interface{} `yaml:"on_success"`
	OnFailure interface{} `yaml:"on_failure"`
}

// ResolvedNotification is the fully-resolved notification config for a single job,
// after merging task → job → top-level → defaults.
type ResolvedNotification struct {
	Email     string
	OnStart   bool
	OnSuccess bool
	OnFailure bool
}

// DefaultNotification returns a ResolvedNotification with all triggers disabled.
// Users must explicitly opt in to each notification type.
func DefaultNotification() ResolvedNotification {
	return ResolvedNotification{}
}

// ResolveNotification merges three levels of NotificationConfig, each level
// overriding the next. The top level is the task config's top-level
// notifications, then job/cluster level, then task level. Nil pointers are
// skipped.
func ResolveNotification(taskLevel, jobLevel, topLevel *NotificationConfig) ResolvedNotification {
	layers := []*NotificationConfig{topLevel, jobLevel, taskLevel}
	r := DefaultNotification()
	for _, l := range layers {
		if l == nil {
			continue
		}
		if l.Email != "" {
			r.Email = l.Email
		}
		if l.OnStart != nil {
			r.OnStart = strings.ToLower(fmt.Sprintf("%v", l.OnStart)) == "true"
		}
		if l.OnSuccess != nil {
			r.OnSuccess = strings.ToLower(fmt.Sprintf("%v", l.OnSuccess)) == "true"
		}
		if l.OnFailure != nil {
			r.OnFailure = strings.ToLower(fmt.Sprintf("%v", l.OnFailure)) == "true"
		}
	}
	return r
}

// TaskConfig mirrors the py-runner tasks.yaml format (backward compatible).
type TaskConfig struct {
	Name          string              `yaml:"name"`
	Info          string              `yaml:"info"`
	Env           map[string]string   `yaml:"env"`
	Schedule      *ScheduleConfig     `yaml:"schedule,omitempty"`
	Notifications *NotificationConfig `yaml:"notifications,omitempty"`
	Jobs          []JobConfig         `yaml:"jobs"`
}

// JobConfig represents one entry in the `jobs:` list — either a standalone
// task or a cluster group.
type JobConfig struct {
	// Cluster group fields
	Cluster string      `yaml:"cluster"`
	Tasks   []TaskEntry `yaml:"tasks"`

	// Standalone / shared fields
	Name              string              `yaml:"name"`
	Command           string              `yaml:"command"`
	Priority          interface{}         `yaml:"priority"` // int or string (supports ${VAR})
	WaitForCompletion bool                `yaml:"wait_for_completion"`
	RunOn             string              `yaml:"run_on"` // always | success | failure
	Env               map[string]string   `yaml:"env"`
	Disabled          interface{}         `yaml:"disabled"` // bool or string
	Enabled           interface{}         `yaml:"enabled"`  // bool or string (inverse of disabled)
	IgnoreErrors      interface{}         `yaml:"ignore_errors"`
	Notifications     *NotificationConfig `yaml:"notifications,omitempty"`
}

// TaskEntry is a task within a cluster group.
type TaskEntry struct {
	Name         string              `yaml:"name"`
	Command      string              `yaml:"command"`
	Env          map[string]string   `yaml:"env"`
	Disabled     interface{}         `yaml:"disabled"`
	Enabled      interface{}         `yaml:"enabled"`
	IgnoreErrors interface{}         `yaml:"ignore_errors"`
	Notifications *NotificationConfig `yaml:"notifications,omitempty"`
}

// LoadServerConfig reads and parses a server config YAML file.
func LoadServerConfig(path string) (*ServerConfig, error) {
	cfg := &ServerConfig{
		GRPCAddr:   ":50051",
		HTTPAddr:   ":8080",
		DBPath:     "go-runner.db",
		LogLevel:   "info",
		ConfigsDir: "/home/ansible/tasks",
		ReportsDir: "./reports",
	}
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading server config %q: %w", path, err)
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing server config %q: %w", path, err)
	}
	return cfg, nil
}

// LoadTaskConfig reads and parses a tasks YAML file (py-runner format).
func LoadTaskConfig(path string) (*TaskConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading task config %q: %w", path, err)
	}
	var cfg TaskConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing task config %q: %w", path, err)
	}
	return &cfg, nil
}

// LoadWebConfig reads and parses a web server config YAML file.
func LoadWebConfig(path string) (*WebConfig, error) {
	cfg := &WebConfig{
		HTTPAddr:   ":3000",
		ServerAddr: "localhost:50051",
		ReportsDir: "./reports",
		TLS:        false,
		CertFile:   "",
		KeyFile:    "",
	}
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading web config %q: %w", path, err)
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing web config %q: %w", path, err)
	}
	return cfg, nil
}
