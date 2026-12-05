package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Config holds EchonetGO configuration (from etc/ YAML and/or environment).
type Config struct {
	ListenAddr           string     `yaml:"listen_addr" json:"listen_addr"`
	ScrapeTimeoutSec     int        `yaml:"scrape_timeout_sec" json:"scrape_timeout_sec"`
	StrictSourcePort3610 bool       `yaml:"strict_source_port_3610" json:"strict_source_port_3610"`
	DevicesPath          string     `yaml:"devices_path" json:"devices_path"`
	SpecsDir             string     `yaml:"specs_dir" json:"specs_dir"`
	MetricsEnabled       bool       `yaml:"metrics_enabled" json:"metrics_enabled"`
	NotificationsEnabled bool       `yaml:"notifications_enabled" json:"notifications_enabled"`
	ForcePolling         bool       `yaml:"force_polling" json:"force_polling"`
	MulticastInterfaces  []string   `yaml:"multicast_interfaces" json:"multicast_interfaces"`
	Devices              []Device   `yaml:"devices" json:"devices"`
	MQTT                 MQTTConfig `yaml:"mqtt" json:"mqtt"`
}

// MQTTConfig holds optional MQTT settings for HA auto-discovery.
// If Broker is empty, MQTT publishing is disabled.
type MQTTConfig struct {
	Broker          string `yaml:"broker" json:"broker"`
	Username        string `yaml:"username" json:"username"`
	Password        string `yaml:"password" json:"password"`
	TopicPrefix     string `yaml:"topic_prefix" json:"topic_prefix"`
	DiscoveryPrefix string `yaml:"discovery_prefix" json:"discovery_prefix"`
}

// MQTTEnabled returns true if MQTT publishing is configured.
func (c *Config) MQTTEnabled() bool {
	return c.MQTT.Broker != ""
}

// Device is a single ECHONET device to poll.
type Device struct {
	Name           string            `yaml:"name" json:"name"`
	IP             string            `yaml:"ip" json:"ip"`
	Class          string            `yaml:"class" json:"class"`
	Manufacturer   string            `yaml:"manufacturer,omitempty" json:"manufacturer,omitempty"`
	Model          string            `yaml:"model,omitempty" json:"model,omitempty"`
	Labels         map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
	ScrapeInterval string            `yaml:"scrape_interval,omitempty" json:"scrape_interval,omitempty"`
}

// Load reads configuration purely from environment variables and the devices file.
// Devices can come from devices_path (YAML/JSON), or from ECHONET_DEVICES JSON env.
func Load() (*Config, error) {
	cfg := &Config{
		ListenAddr:           ":9191",
		ScrapeTimeoutSec:     15,
		StrictSourcePort3610: true,
		NotificationsEnabled: true,
	}

	cfg.DevicesPath = os.Getenv("ECHONET_DEVICES_PATH")
	if cfg.DevicesPath == "" {
		cfg.DevicesPath = "etc/devices.yaml"
	}

	// MQTT defaults
	if cfg.MQTT.TopicPrefix == "" {
		cfg.MQTT.TopicPrefix = "echonetgo"
	}
	if cfg.MQTT.DiscoveryPrefix == "" {
		cfg.MQTT.DiscoveryPrefix = "homeassistant"
	}

	if err := applyEnvOverrides(cfg); err != nil {
		return nil, err
	}

	if err := loadAdditionalDevices(cfg); err != nil {
		return nil, err
	}

	cfg.Sanitize()

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func applyEnvOverrides(cfg *Config) error {
	applyStringEnv(&cfg.ListenAddr, "ECHONET_LISTEN_ADDR")
	if v := os.Getenv("ECHONET_SCRAPE_TIMEOUT_SEC"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("ECHONET_SCRAPE_TIMEOUT_SEC: invalid %q (want positive integer)", v)
		}
		cfg.ScrapeTimeoutSec = n
	}

	boolOverrides := []struct {
		key string
		dst *bool
	}{
		{"ECHONET_STRICT_SOURCE_PORT_3610", &cfg.StrictSourcePort3610},
		{"ECHONET_METRICS_ENABLED", &cfg.MetricsEnabled},
		{"ECHONET_NOTIFICATIONS_ENABLED", &cfg.NotificationsEnabled},
		{"ECHONET_FORCE_POLLING", &cfg.ForcePolling},
	}
	for _, b := range boolOverrides {
		if err := applyBoolEnv(b.key, b.dst); err != nil {
			return err
		}
	}

	if v := os.Getenv("ECHONET_MULTICAST_INTERFACES"); v != "" {
		var ifaces []string
		for _, part := range strings.Split(v, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				ifaces = append(ifaces, trimmed)
			}
		}
		cfg.MulticastInterfaces = ifaces
	}
	applyStringEnv(&cfg.DevicesPath, "ECHONET_DEVICES_PATH")
	applyStringEnv(&cfg.SpecsDir, "ECHONET_SPECS_DIR")

	return applyMQTTEnvOverrides(&cfg.MQTT)
}

func applyStringEnv(dst *string, keys ...string) {
	for _, key := range keys {
		if v := os.Getenv(key); v != "" {
			*dst = v
			return
		}
	}
}

func applyBoolEnv(key string, dst *bool) error {
	v := os.Getenv(key)
	if v == "" {
		return nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	*dst = b
	return nil
}

func applyMQTTEnvOverrides(m *MQTTConfig) error {
	if err := applyMQTTBrokerEnv(m); err != nil {
		return err
	}
	applyStringEnv(&m.Username, "MQTT_USER", "MQTT_USERNAME")
	applyStringEnv(&m.Password, "MQTT_PASS", "MQTT_PASSWORD")
	applyStringEnv(&m.TopicPrefix, "MQTT_TOPIC_PREFIX")
	applyStringEnv(&m.DiscoveryPrefix, "MQTT_DISCOVERY_PREFIX")
	return nil
}

func applyMQTTBrokerEnv(m *MQTTConfig) error {
	if v := os.Getenv("MQTT_BROKER"); v != "" {
		m.Broker = v
		return nil
	}
	// Fallback to HA Supervisor injected variables
	host := os.Getenv("MQTT_HOST")
	if host == "" {
		host = os.Getenv("MQTT_SERVER")
	}
	if host == "" {
		return nil
	}
	if strings.HasPrefix(host, "tcp://") || strings.HasPrefix(host, "ssl://") {
		m.Broker = host
		return nil
	}
	port := os.Getenv("MQTT_PORT")
	if port == "" {
		port = "1883"
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("MQTT_PORT: invalid port %q (want 1..65535)", port)
	}
	m.Broker = fmt.Sprintf("tcp://%s:%s", host, port)
	return nil
}

// loadAdditionalDevices reads devices from a file or the ECHONET_DEVICES JSON env var.
func loadAdditionalDevices(cfg *Config) error {
	// Devices from file if no devices in main config
	if len(cfg.Devices) == 0 && cfg.DevicesPath != "" {
		devices, err := loadDevicesFile(cfg.DevicesPath)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else {
			cfg.Devices = devices
		}
	}

	// ECHONET_DEVICES JSON env overrides / supplies devices
	if devicesJSON := os.Getenv("ECHONET_DEVICES"); devicesJSON != "" {
		var devices []Device
		if err := json.Unmarshal([]byte(devicesJSON), &devices); err != nil {
			return fmt.Errorf("ECHONET_DEVICES JSON: %w", err)
		}
		cfg.Devices = devices
	}
	return nil
}

// Sanitize cleans up the configuration inputs before validation.
func (c *Config) Sanitize() {
	for i, d := range c.Devices {
		if d.Name != "" {
			c.Devices[i].Name = sanitizeDeviceName(d.Name)
		}
	}
}

var reservedLabelKeys = map[string]bool{
	"device":       true,
	"ip":           true,
	"class":        true,
	"state":        true,
	"manufacturer": true,
	"product_code": true,
	"uid":          true,
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	seenNames := make(map[string]struct{}, len(c.Devices))
	for i, d := range c.Devices {
		if err := validateDevice(i, d, seenNames); err != nil {
			return err
		}
		seenNames[d.Name] = struct{}{}
	}
	return nil
}

func validateDevice(i int, d Device, seenNames map[string]struct{}) error {
	if d.Name == "" {
		return fmt.Errorf("device[%d]: name is required", i)
	}
	if !isValidHADeviceName(d.Name) {
		return fmt.Errorf("device %q: name must contain an ASCII letter or digit and only [a-zA-Z0-9_-]", d.Name)
	}
	if _, dup := seenNames[d.Name]; dup {
		return fmt.Errorf("device %q: duplicate device name", d.Name)
	}
	if d.IP == "" {
		return fmt.Errorf("device %q: ip is required", d.Name)
	}
	if net.ParseIP(d.IP).To4() == nil {
		return fmt.Errorf("device %q: invalid ip %q", d.Name, d.IP)
	}
	if d.Class == "" {
		return fmt.Errorf("device %q: class is required", d.Name)
	}
	if d.ScrapeInterval != "" {
		dur, err := time.ParseDuration(d.ScrapeInterval)
		if err != nil || dur <= 0 {
			return fmt.Errorf("device %q: invalid scrape_interval %q (must be a positive duration)", d.Name, d.ScrapeInterval)
		}
	}
	for k := range d.Labels {
		if err := validateLabelKey(d.Name, k); err != nil {
			return err
		}
	}
	return nil
}

func isValidHADeviceName(name string) bool {
	hasAlnum := false
	for _, r := range name {
		if !isSafeIdentifierChar(r) {
			return false
		}
		if r != '_' && r != '-' {
			hasAlnum = true
		}
	}
	return hasAlnum
}

func isSafeIdentifierChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}

func validateLabelKey(devName, key string) error {
	if key == "" {
		return fmt.Errorf("device %q: label key must not be empty", devName)
	}
	if reservedLabelKeys[key] {
		return fmt.Errorf("device %q: label key %q is reserved", devName, key)
	}
	if strings.HasPrefix(key, "__") {
		return fmt.Errorf("device %q: label key %q must not start with \"__\"", devName, key)
	}
	if !isValidPrometheusLabelName(key) {
		return fmt.Errorf("device %q: invalid Prometheus label key %q (must match ^[a-zA-Z_][a-zA-Z0-9_]*$)", devName, key)
	}
	return nil
}

func isValidPrometheusLabelName(s string) bool {
	for i, r := range s {
		isLetterOrUnderscore := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		isDigit := r >= '0' && r <= '9'
		if i == 0 {
			if !isLetterOrUnderscore {
				return false
			}
			continue
		}
		if !isLetterOrUnderscore && !isDigit {
			return false
		}
	}
	return s != ""
}

func loadDevicesFile(path string) ([]Device, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	ext := filepath.Ext(path)
	var out struct {
		Devices []Device `yaml:"devices" json:"devices"`
	}
	if ext == ".json" {
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("parse devices JSON: %w", err)
		}
	} else {
		if err := yaml.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("parse devices YAML: %w", err)
		}
	}
	return out.Devices, nil
}

// sanitizeDeviceName strips control characters and replaces characters outside
// Home Assistant MQTT object_id safe set [a-zA-Z0-9_-] with '_' so device names
// are safe in logs, MQTT topics, HA entity IDs, and Prometheus labels.
func sanitizeDeviceName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		if isSafeIdentifierChar(r) {
			return r
		}
		return '_'
	}, name)
}
