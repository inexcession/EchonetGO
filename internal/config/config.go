package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
		cfg.MulticastInterfaces = strings.Split(v, ",")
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

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	for i, d := range c.Devices {
		if d.Name == "" {
			return fmt.Errorf("device[%d]: name is required", i)
		}
		if d.IP == "" {
			return fmt.Errorf("device %q: ip is required", d.Name)
		}
		if d.Class == "" {
			return fmt.Errorf("device %q: class is required", d.Name)
		}
	}
	return nil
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

// sanitizeDeviceName strips characters that are unsafe in log output, MQTT
// topics, or Prometheus labels. Keeps all printable Unicode (including CJK,
// accented Latin, etc.) but removes:
//   - C0/C1 control characters (U+0000–U+001F, U+007F–U+009F) — prevents
//     log injection and ANSI escape sequences
//   - MQTT topic separator '/' — would break topic structure
//   - MQTT wildcards '+' and '#' — could cause unexpected subscriptions
func sanitizeDeviceName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		switch r {
		case '/', '+', '#':
			return '_'
		}
		return r
	}, name)
}
