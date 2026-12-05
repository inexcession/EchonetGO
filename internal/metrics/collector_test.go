package metrics

import (
	"strings"
	"testing"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/poller"
	"github.com/inexcession/echonetgo/internal/specs"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCollectorEmitsScrapeMetrics(t *testing.T) {
	cfg := &config.Config{
		Devices: []config.Device{
			{Name: "test_battery", IP: "192.168.1.10", Class: "storage_battery"},
		},
	}
	deviceSpecs := map[string]*specs.DeviceSpec{
		"storage_battery": {
			Metrics: []specs.MetricSpec{
				{EPC: 0xE4, Name: "soc_percent", Help: "State of charge.", Type: "gauge"},
			},
		},
	}

	cache := poller.NewCache()
	collector := NewCollector(cfg, cache, deviceSpecs)

	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(collector)

	metrics, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	names := make(map[string]bool)
	for _, mf := range metrics {
		names[mf.GetName()] = true
	}

	for _, want := range []string{"echonet_scrape_success", "echonet_scrape_duration_seconds", "echonet_device_info"} {
		if !names[want] {
			t.Errorf("missing expected metric %q", want)
		}
	}
}

func TestCollectorEmitsDeviceMetrics(t *testing.T) {
	cfg := &config.Config{
		Devices: []config.Device{
			{Name: "test_battery", IP: "192.168.1.10", Class: "storage_battery"},
		},
	}
	deviceSpecs := map[string]*specs.DeviceSpec{
		"storage_battery": {
			Metrics: []specs.MetricSpec{
				{EPC: 0xE4, Name: "soc_percent", Help: "State of charge.", Type: "gauge"},
			},
		},
	}

	cache := poller.NewCache()
	dev := cfg.Devices[0]
	cache.Update(dev, "g1", 0, true, 0.5, map[string]echonet.MetricValue{
		"soc_percent": {Value: 85, Type: "gauge"},
	}, "")
	cache.UpdateInfo(dev, echonet.DeviceInfo{Manufacturer: "TestMfr", ProductCode: "TestModel", UID: "abc123"})

	collector := NewCollector(cfg, cache, deviceSpecs)

	expected := `
		# HELP echonet_battery_soc_percent State of charge.
		# TYPE echonet_battery_soc_percent gauge
		echonet_battery_soc_percent{class="storage_battery",device="test_battery",ip="192.168.1.10"} 85
	`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected), "echonet_battery_soc_percent"); err != nil {
		t.Errorf("metric mismatch: %v", err)
	}
}

func TestCollectorEmitsEnumMetrics(t *testing.T) {
	cfg := &config.Config{
		Devices: []config.Device{
			{Name: "test_ac", IP: "192.168.1.11", Class: "home_ac"},
		},
	}
	deviceSpecs := map[string]*specs.DeviceSpec{
		"home_ac": {
			Metrics: []specs.MetricSpec{
				{
					EPC:  0xB0,
					Name: "operation_mode",
					Help: "Current operation mode.",
					Type: "gauge",
					Enum: map[int]string{
						0x41: "Auto",
						0x42: "Cool",
						0x43: "Heat",
					},
				},
			},
		},
	}

	cache := poller.NewCache()
	dev := cfg.Devices[0]
	cache.Update(dev, "g1", 0, true, 0.5, map[string]echonet.MetricValue{
		"operation_mode": {Value: 0x42, Type: "gauge"},
	}, "")

	collector := NewCollector(cfg, cache, deviceSpecs)

	expected := `
		# HELP echonet_ac_operation_mode_info Current operation mode (1 if active, else 0)
		# TYPE echonet_ac_operation_mode_info gauge
		echonet_ac_operation_mode_info{class="home_ac",device="test_ac",ip="192.168.1.11",state="auto"} 0
		echonet_ac_operation_mode_info{class="home_ac",device="test_ac",ip="192.168.1.11",state="cool"} 1
		echonet_ac_operation_mode_info{class="home_ac",device="test_ac",ip="192.168.1.11",state="heat"} 0
	`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected), "echonet_ac_operation_mode_info"); err != nil {
		t.Errorf("enum metric mismatch: %v", err)
	}
}

func TestCollectorNoPanicOnStateSuffix(t *testing.T) {
	// This test reproduces the case that caused a runtime panic:
	// a base metric already ending in "_state" colliding with the enum state descriptor.
	cfg := &config.Config{
		Devices: []config.Device{
			{Name: "test_battery", IP: "192.168.1.10", Class: "storage_battery"},
		},
	}
	deviceSpecs := map[string]*specs.DeviceSpec{
		"storage_battery": {
			Metrics: []specs.MetricSpec{
				{
					EPC:  0xD2,
					Name: "working_operation_state",
					Help: "Working state.",
					Type: "gauge",
					Enum: map[int]string{
						0x42: "Charging",
						0x43: "Discharging",
					},
				},
			},
		},
	}

	cache := poller.NewCache()
	dev := cfg.Devices[0]
	cache.Update(dev, "g1", 0, true, 0.5, map[string]echonet.MetricValue{
		"working_operation_state": {Value: 0x42, Type: "gauge"},
	}, "")

	collector := NewCollector(cfg, cache, deviceSpecs)

	registry := prometheus.NewRegistry()
	// This call used to panic because both descriptors had the same FQName
	// but different label sets (one with "state", one without).
	if err := registry.Register(collector); err != nil {
		t.Fatalf("failed to register collector: %v", err)
	}

	// Verify that both metrics are distinct and present
	mfs, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}

	foundRaw := false
	foundInfo := false
	for _, mf := range mfs {
		if mf.GetName() == "echonet_battery_working_operation_state" {
			foundRaw = true
		}
		if mf.GetName() == "echonet_battery_working_operation_state_info" {
			foundInfo = true
		}
	}

	if !foundRaw {
		t.Error("missing raw metric echonet_battery_working_operation_state")
	}
	if !foundInfo {
		t.Error("missing info metric echonet_battery_working_operation_state_info")
	}
}

func TestSubsystemForClass(t *testing.T) {
	tests := []struct {
		class, want string
	}{
		{"storage_battery", "battery"},
		{"home_solar", "solar"},
		{"home_ac", "ac"},
		{"power_dist_board", "power_dist_board"},
	}
	for _, tt := range tests {
		if got := subsystemForClass(tt.class); got != tt.want {
			t.Errorf("subsystemForClass(%q) = %q, want %q", tt.class, got, tt.want)
		}
	}
}

func TestSanitizeEnumLabel(t *testing.T) {
	tests := []struct {
		input, want string
	}{
		{"Charging", "charging"},
		{"rapid charging", "rapid_charging"},
		{"ON/OFF", "on_off"},
		{"  ", "value"},
		{"100% Full", "100_full"},
	}
	for _, tt := range tests {
		if got := sanitizeEnumLabel(tt.input); got != tt.want {
			t.Errorf("sanitizeEnumLabel(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestCollectorEmitsVendorOverrideMetricsAndPedanticRegistry(t *testing.T) {
	for _, class := range []string{"home_ac", "home_ac_000006"} {
		t.Run(class, func(t *testing.T) {
			cfg := &config.Config{
				Devices: []config.Device{
					{Name: "ac_mitsubishi", IP: "192.0.2.10", Class: class},
				},
			}
			deviceSpecs := map[string]*specs.DeviceSpec{
				"home_ac": {
					Metrics: []specs.MetricSpec{
						{
							EPC: 0xA0, Name: "air_flow_rate", Help: "Air flow rate.", Type: "gauge",
							Enum: map[int]string{0x41: "auto", 0x31: "level_1"},
						},
					},
				},
				"home_ac_000006": {
					Metrics: []specs.MetricSpec{
						{
							EPC: 0xA0, Name: "air_flow_rate", Help: "Air flow rate (vendor).", Type: "gauge",
							Enum: map[int]string{0x41: "auto", 0x32: "lowest"},
						},
						{
							EPC: 0xD0, Name: "thermostat_state", Help: "Vendor-only thermostat state.", Type: "gauge",
						},
					},
				},
			}

			cache := poller.NewCache()
			dev := cfg.Devices[0]
			cache.UpdateInfo(dev, echonet.DeviceInfo{
				Manufacturer:     "Mitsubishi Electric",
				ManufacturerCode: "000006",
				ProductCode:      "MAC-900IF",
				UID:              "uid-mac",
			})
			cache.Update(dev, "1m", 0, true, 0.2, map[string]echonet.MetricValue{
				"air_flow_rate":    {Value: 0x32, Type: "gauge"},
				"thermostat_state": {Value: 1, Type: "gauge"},
			}, "")

			collector := NewCollector(cfg, cache, deviceSpecs)
			registry := prometheus.NewPedanticRegistry()
			registry.MustRegister(collector)

			mfs, err := registry.Gather()
			if err != nil {
				t.Fatalf("pedantic gather failed: %v", err)
			}

			names := make(map[string]bool)
			for _, mf := range mfs {
				names[mf.GetName()] = true
			}
			if !names["echonet_ac_thermostat_state"] {
				t.Fatalf("missing vendor-only metric echonet_ac_thermostat_state in %v", names)
			}

			expected := `
		# HELP echonet_ac_air_flow_rate_info Air flow rate (1 if active, else 0)
		# TYPE echonet_ac_air_flow_rate_info gauge
		echonet_ac_air_flow_rate_info{class="home_ac",device="ac_mitsubishi",ip="192.0.2.10",state="auto"} 0
		echonet_ac_air_flow_rate_info{class="home_ac",device="ac_mitsubishi",ip="192.0.2.10",state="lowest"} 1
	`
			if err := testutil.CollectAndCompare(collector, strings.NewReader(strings.ReplaceAll(expected, `class="home_ac"`, `class="`+class+`"`)), "echonet_ac_air_flow_rate_info"); err != nil {
				t.Errorf("vendor enum metric mismatch: %v", err)
			}
		})
	}
}
