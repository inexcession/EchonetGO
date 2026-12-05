package specs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var (
	vendorSuffixRe    = regexp.MustCompile(`_[0-9a-f]{6}$`)
	placeholderNameRe = regexp.MustCompile(`(?i)^epc_[0-9a-f]{2}$`)
)

// TestLoad_RepoSpecSanity enforces repo-wide invariants across all curated
// YAML specifications in etc/specs/:
//  1. No duplicate base EOJs among non-vendor specs.
//  2. No placeholder metric names (epc_xx) or placeholder help strings ("EPC 0x...").
//  3. Explicit ha_unit / ha_state_class values are never clobbered by inference.
//  4. All climate, light, pre_set, and multiplier_epc EPC references exist in metrics.
func TestLoad_RepoSpecSanity(t *testing.T) {
	cwd, _ := os.Getwd()
	specsDir := filepath.Join(cwd, "..", "..", "etc", "specs")
	if _, err := os.Stat(specsDir); err != nil {
		t.Fatalf("etc/specs not found at %s: %v", specsDir, err)
	}

	loaded, err := Load(specsDir)
	if err != nil {
		t.Fatalf("Load(%s) error = %v", specsDir, err)
	}
	if len(loaded) == 0 {
		t.Fatalf("Load(%s) returned 0 specs", specsDir)
	}

	baseEOJs := make(map[[2]byte]string)

	for class, spec := range loaded {
		if !vendorSuffixRe.MatchString(class) {
			if prev, dup := baseEOJs[[2]byte(spec.EOJ[:2])]; dup {
				t.Errorf("duplicate base EOJ 0x%02x%02x%02x in %s and %s", spec.EOJ[0], spec.EOJ[1], spec.EOJ[2], prev, class)
			} else {
				baseEOJs[[2]byte(spec.EOJ[:2])] = class
			}
		}

		checkSpecMetricsAndRefs(t, specsDir, class, spec)
	}
}

func checkSpecMetricsAndRefs(t *testing.T, specsDir, class string, spec *DeviceSpec) {
	t.Helper()

	epcs := make(map[byte]MetricSpec, len(spec.Metrics))
	for _, m := range spec.Metrics {
		epcs[m.EPC] = m
		if m.HADeviceClass == "energy" && m.HAStateClass == "measurement" {
			t.Errorf("%s/%s: invalid energy state class", class, m.Name)
		}
		if placeholderNameRe.MatchString(m.Name) {
			t.Errorf("%s: placeholder metric name %q (epc 0x%02x)", class, m.Name, m.EPC)
		}
		if strings.HasPrefix(m.Help, "EPC 0x") {
			t.Errorf("%s/%s: placeholder help text %q", class, m.Name, m.Help)
		}
		if m.PreSetEPC != 0 {
			if _, ok := epcs[m.PreSetEPC]; !ok {
				if FindMetricSpecByEPC(spec.Metrics, m.PreSetEPC) == nil {
					t.Errorf("%s/%s: pre_set.epc 0x%02x not found in metrics", class, m.Name, m.PreSetEPC)
				}
			}
		}
		if m.MultiplierEPC != 0 && FindMetricSpecByEPC(spec.Metrics, m.MultiplierEPC) == nil {
			t.Errorf("%s/%s: multiplier_epc 0x%02x not found in metrics", class, m.Name, m.MultiplierEPC)
		}
	}

	if cl := spec.Climate; cl != nil {
		for label, epc := range map[string]byte{
			"mode_epc":                cl.ModeEPC,
			"temperature_epc":         cl.TemperatureEPC,
			"current_temperature_epc": cl.CurrentTemperatureEPC,
			"fan_mode_epc":            cl.FanModeEPC,
		} {
			if epc != 0 && FindMetricSpecByEPC(spec.Metrics, epc) == nil {
				t.Errorf("%s: climate.%s (0x%02x) not found in metrics", class, label, epc)
			}
		}
	}

	if lt := spec.Light; lt != nil {
		for label, epc := range map[string]byte{
			"brightness_epc":    lt.BrightnessEPC,
			"color_setting_epc": lt.ColorSettingEPC,
			"scene_epc":         lt.SceneEPC,
		} {
			if epc != 0 && FindMetricSpecByEPC(spec.Metrics, epc) == nil {
				t.Errorf("%s: light.%s (0x%02x) not found in metrics", class, label, epc)
			}
		}
	}

	// Verify raw YAML explicit ha_unit / ha_state_class are preserved verbatim.
	rawBytes, err := os.ReadFile(filepath.Join(specsDir, class+".yaml"))
	if err != nil {
		t.Fatalf("read raw %s.yaml: %v", class, err)
	}
	var raw deviceYAML
	if err := yaml.Unmarshal(rawBytes, &raw); err != nil {
		t.Fatalf("unmarshal raw %s.yaml: %v", class, err)
	}
	for _, rm := range raw.Metrics {
		loadedM := FindMetricSpecByName(spec.Metrics, rm.Name)
		if loadedM == nil {
			t.Errorf("%s: raw metric %q missing after Load", class, rm.Name)
			continue
		}
		if rm.HAUnit != "" && loadedM.HAUnit != rm.HAUnit {
			t.Errorf("%s/%s: explicit ha_unit %q clobbered to %q", class, rm.Name, rm.HAUnit, loadedM.HAUnit)
		}
		if (rm.HAStateClass != "" || rm.HADeviceClass != "" || rm.HAUnit != "") && loadedM.HAStateClass != rm.HAStateClass {
			t.Errorf("%s/%s: explicit ha_state_class %q clobbered to %q", class, rm.Name, rm.HAStateClass, loadedM.HAStateClass)
		}
		if rm.HADeviceClass != "" && loadedM.HADeviceClass != rm.HADeviceClass {
			t.Errorf("%s/%s: explicit ha_device_class %q clobbered to %q", class, rm.Name, rm.HADeviceClass, loadedM.HADeviceClass)
		}
		if _, hasEPC := epcs[byte(rm.EPC)]; !hasEPC {
			t.Errorf("%s/%s: EPC %s missing", class, rm.Name, fmt.Sprintf("0x%02x", rm.EPC))
		}
	}
}

func TestRepoHAMetadata(t *testing.T) {
	loaded, err := Load("../../etc/specs")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		class       string
		epc         byte
		state, unit string
	}{
		{"electric_vehicle_charger", 0xe7, "", "Wh"},
		{"electric_vehicle_charger", 0xeb, "", "Wh"},
		{"electric_water_heater", 0xd3, "", "°C"},
		{"electric_water_heater", 0xe2, "", "L"},
		{"water_flow_sensor", 0xe0, "total_increasing", "m³"},
	} {
		m := FindMetricSpecByEPC(loaded[tc.class].Metrics, tc.epc)
		if m == nil || m.HAStateClass != tc.state || m.HAUnit != tc.unit {
			t.Errorf("%s/%#x: got %+v, want state %q unit %q", tc.class, tc.epc, m, tc.state, tc.unit)
		}
	}
}
