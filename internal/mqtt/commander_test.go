package mqtt

import (
	"context"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/poller"
	"github.com/inexcession/echonetgo/internal/specs"
)

func TestNormalizeClimateSetpoint(t *testing.T) {
	intMs := specs.MetricSpec{Scale: 1}
	autoMs := specs.MetricSpec{Scale: 0}
	fineMs := specs.MetricSpec{Scale: 0.1}

	cases := []struct {
		name    string
		req     float64
		prev    float64
		hasPrev bool
		ms      specs.MetricSpec
		want    float64
	}{
		{"integer passthrough", 22.0, 22.0, true, intMs, 22.0},
		{"half up when raising", 22.5, 22.0, true, intMs, 23.0},
		{"half down when lowering", 22.5, 23.0, true, intMs, 22.0},
		{"half equal to prev rounds up", 22.5, 22.5, true, intMs, 23.0},
		{"half no prev uses math.Round", 22.5, 0, false, intMs, 23.0},
		{"sub-half fraction nearest", 22.3, 22.0, true, intMs, 22.0},
		{"super-half fraction nearest", 22.7, 22.0, true, intMs, 23.0},
		{"scale zero treated as one", 22.5, 22.0, true, autoMs, 23.0},
		{"sub-integer scale passthrough", 22.5, 22.0, true, fineMs, 22.5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeClimateSetpoint(tc.req, tc.prev, tc.hasPrev, tc.ms)
			if got != tc.want {
				t.Fatalf("normalizeClimateSetpoint(%v, %v, %v, scale=%v) = %v, want %v",
					tc.req, tc.prev, tc.hasPrev, tc.ms.Scale, got, tc.want)
			}
		})
	}
}

type mockReconciler struct {
	called bool
	dev    config.Device
}

func (m *mockReconciler) ReconcileDevice(_ context.Context, dev config.Device, _ [3]byte) {
	m.called = true
	m.dev = dev
}

func TestCommander_WritableCheck_PermissiveFallback(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "ac_test", IP: "192.168.1.50", Class: "home_ac"}
	cfg := &config.Config{Devices: []config.Device{dev}}
	cmd := NewCommander(nil, cache, cfg, "test")
	mockRec := &mockReconciler{}
	cmd.SetReconciler(mockRec)

	climateSpec := &specs.ClimateSpec{TemperatureEPC: 0xB3}
	metricSpecs := []specs.MetricSpec{{EPC: 0xB3, Name: "set_temperature_celsius", Size: 1}}

	// When hasMap is false: should trigger reconciler and proceed (not drop before network)
	// (Note: it will fail on c.client == nil when calling SendSet, but it should NOT return early at the writable check)
	defer func() {
		_ = recover() // Catch nil client dereference if it gets past the check
	}()

	cmd.handleClimateTemperature(context.Background(), "192.168.1.50:3610", [3]byte{1, 0x30, 1}, &dev, "24", climateSpec, metricSpecs, nil, false)

	if !mockRec.called {
		t.Fatal("expected reconciler to be called when hasMap is false")
	}
	if mockRec.dev.Name != "ac_test" {
		t.Fatalf("reconciler called with dev %q, want ac_test", mockRec.dev.Name)
	}
}

func TestCommander_WritableCheck_EnforcesWhenMapPresent(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "ac_test", IP: "192.168.1.50", Class: "home_ac"}
	cfg := &config.Config{Devices: []config.Device{dev}}
	cmd := NewCommander(nil, cache, cfg, "test")
	mockRec := &mockReconciler{}
	cmd.SetReconciler(mockRec)

	climateSpec := &specs.ClimateSpec{TemperatureEPC: 0xB3}
	metricSpecs := []specs.MetricSpec{{EPC: 0xB3, Name: "set_temperature_celsius", Size: 1}}
	writable := map[byte]struct{}{0x80: {}} // 0xB3 is NOT writable

	// When hasMap is true and 0xB3 not in writable: must return early WITHOUT calling client or reconciler
	cmd.handleClimateTemperature(context.Background(), "192.168.1.50:3610", [3]byte{1, 0x30, 1}, &dev, "24", climateSpec, metricSpecs, writable, true)

	if mockRec.called {
		t.Fatal("reconciler should NOT be called when hasMap is true")
	}
}

func TestCommander_HandleClimateMode_WritableCheck(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "ac_test", IP: "192.168.1.50", Class: "home_ac"}
	cfg := &config.Config{Devices: []config.Device{dev}}
	cmd := NewCommander(nil, cache, cfg, "test")
	mockRec := &mockReconciler{}
	cmd.SetReconciler(mockRec)

	valCool := 0x42
	climateSpec := &specs.ClimateSpec{ModeEPC: 0xB0, Modes: map[string]*int{"cool": &valCool}}
	metricSpecs := []specs.MetricSpec{
		{EPC: 0x80, Name: "operation_status", Size: 1},
		{EPC: 0xB0, Name: "operation_mode", Size: 1},
	}

	// 1. When hasMap is true but 0xB0 is not writable: returns early
	writable := map[byte]struct{}{0x80: {}}
	cmd.handleClimateMode(context.Background(), "192.168.1.50:3610", [3]byte{1, 0x30, 1}, &dev, "cool", climateSpec, metricSpecs, writable, true)
	if mockRec.called {
		t.Fatal("reconciler should NOT be called when hasMap is true")
	}

	// 2. When hasMap is false: triggers reconciler
	defer func() { _ = recover() }()
	cmd.handleClimateMode(context.Background(), "192.168.1.50:3610", [3]byte{1, 0x30, 1}, &dev, "cool", climateSpec, metricSpecs, nil, false)
	if !mockRec.called {
		t.Fatal("expected reconciler to be called when hasMap is false")
	}
}

func TestCommander_MergePropsToCache(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "ac_test", IP: "192.168.1.50", Class: "home_ac"}
	cache.SetDeviceSpecs(dev, []specs.MetricSpec{
		{EPC: 0x80, Name: "operation_status", Size: 1, Scale: 1, Type: "gauge"},
		{EPC: 0xB3, Name: "set_temperature_celsius", Size: 1, Scale: 1, Type: "gauge"},
	})
	cmd := NewCommander(nil, cache, &config.Config{}, "test")

	// Merge only 0x80
	props := []echonet.Property{
		{EPC: 0x80, PDC: 1, EDT: []byte{0x30}},
		{EPC: 0xB3, PDC: 1, EDT: []byte{0x18}}, // 24 deg
	}
	cmd.mergePropsToCache(&dev, props, []byte{0x80})

	_, _, _, metrics := cache.Get(dev)
	if metrics["operation_status"].Value != 0x30 {
		t.Fatalf("operation_status = %v, want 0x30", metrics["operation_status"].Value)
	}
	// 0xB3 was not in requested epcs, so it should not be merged
	if _, ok := metrics["set_temperature_celsius"]; ok {
		t.Fatal("set_temperature_celsius should not be merged when not requested")
	}
}

func TestPendingUpdatesMatch(t *testing.T) {
	cases := []struct {
		name    string
		props   []echonet.Property
		updates []pendingUpdate
		want    bool
	}{
		{
			name:    "empty updates",
			props:   nil,
			updates: nil,
			want:    true,
		},
		{
			name: "all match with extra prop",
			props: []echonet.Property{
				{EPC: 0x80, EDT: []byte{0x30}},
				{EPC: 0xB0, EDT: []byte{0x42}},
				{EPC: 0xB3, EDT: []byte{0x18}},
			},
			updates: []pendingUpdate{
				{epc: 0x80, edt: []byte{0x30}},
				{epc: 0xB0, edt: []byte{0x42}},
			},
			want: true,
		},
		{
			name: "missing epc",
			props: []echonet.Property{
				{EPC: 0x80, EDT: []byte{0x30}},
			},
			updates: []pendingUpdate{
				{epc: 0x80, edt: []byte{0x30}},
				{epc: 0xB0, edt: []byte{0x42}},
			},
			want: false,
		},
		{
			name: "mismatched edt",
			props: []echonet.Property{
				{EPC: 0x80, EDT: []byte{0x31}},
			},
			updates: []pendingUpdate{
				{epc: 0x80, edt: []byte{0x30}},
			},
			want: false,
		},
		{
			name: "duplicate epc checks first occurrence",
			props: []echonet.Property{
				{EPC: 0x80, EDT: []byte{0x31}},
				{EPC: 0x80, EDT: []byte{0x30}},
			},
			updates: []pendingUpdate{
				{epc: 0x80, edt: []byte{0x30}},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pendingUpdatesMatch(tc.props, tc.updates); got != tc.want {
				t.Fatalf("pendingUpdatesMatch() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCommander_HandlePowerCommand_Validation(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "light_test", IP: "192.168.1.51", Class: "general_lighting"}
	cfg := &config.Config{Devices: []config.Device{dev}}
	cmd := NewCommander(nil, cache, cfg, "test")
	mockRec := &mockReconciler{}
	cmd.SetReconciler(mockRec)

	// Not writable when map is present -> returns early without reconciler
	writable := map[byte]struct{}{0xB0: {}}
	cmd.handlePowerCommand(context.Background(), "192.168.1.51:3610", [3]byte{2, 0x90, 1}, &dev, "ON", "light power", writable, true)
	if mockRec.called {
		t.Fatal("reconciler should NOT be called when hasMap is true")
	}

	// No map + invalid payload -> triggers reconciler and returns cleanly without touching client
	cmd.handlePowerCommand(context.Background(), "192.168.1.51:3610", [3]byte{2, 0x90, 1}, &dev, "INVALID", "power", nil, false)
	if !mockRec.called {
		t.Fatal("expected reconciler to be called when hasMap is false")
	}
}

func TestCommander_HandleLightEffect_Validation(t *testing.T) {
	cache := poller.NewCache()
	dev := config.Device{Name: "light_test", IP: "192.168.1.51", Class: "general_lighting"}
	cfg := &config.Config{Devices: []config.Device{dev}}
	cmd := NewCommander(nil, cache, cfg, "test")

	eoj := [3]byte{2, 0x90, 1}
	addr := "192.168.1.51:3610"
	writable := map[byte]struct{}{0xB6: {}, 0xC0: {}}

	// Neither ColorSettingEPC nor SceneEPC set -> returns cleanly
	cmd.handleLightEffect(context.Background(), addr, eoj, &dev, "warm", &specs.LightSpec{}, nil, writable, true)

	// ColorSettingEPC set, unknown payload -> returns cleanly
	colorSpec := &specs.LightSpec{
		ColorSettingEPC: 0xB6,
		ColorSettings:   map[string]int{"daylight": 0x42},
	}
	cmd.handleLightEffect(context.Background(), addr, eoj, &dev, "unknown", colorSpec, nil, writable, true)

	// SceneEPC set, invalid and out-of-range payloads -> return cleanly
	sceneSpec := &specs.LightSpec{
		SceneEPC:  0xC0,
		MaxScenes: 4,
	}
	cmd.handleLightEffect(context.Background(), addr, eoj, &dev, "not_a_scene", sceneSpec, nil, writable, true)
	cmd.handleLightEffect(context.Background(), addr, eoj, &dev, "scene_0", sceneSpec, nil, writable, true)
	cmd.handleLightEffect(context.Background(), addr, eoj, &dev, "scene_5", sceneSpec, nil, writable, true)
}

type fakeMessage struct {
	topic   string
	payload []byte
}

func (m fakeMessage) Duplicate() bool   { return false }
func (m fakeMessage) Qos() byte         { return 1 }
func (m fakeMessage) Retained() bool    { return false }
func (m fakeMessage) Topic() string     { return m.topic }
func (m fakeMessage) MessageID() uint16 { return 1 }
func (m fakeMessage) Payload() []byte   { return m.payload }
func (m fakeMessage) Ack()              {}

var _ pahomqtt.Message = fakeMessage{}

func TestCommander_MultiSegmentTopicPrefix(t *testing.T) {
	cache := poller.NewCache()
	acDev := config.Device{Name: "ac_living", IP: "192.0.2.50", Class: "home_ac"}
	ltDev := config.Device{Name: "ceiling_light", IP: "192.0.2.51", Class: "general_lighting"}
	cfg := &config.Config{Devices: []config.Device{acDev, ltDev}}

	cache.SetDeviceEOJ(acDev, [3]byte{1, 0x30, 1})
	cache.SetDeviceEOJ(ltDev, [3]byte{2, 0x90, 1})
	cache.SetDeviceSpecs(acDev, []specs.MetricSpec{
		{EPC: 0x80, Name: "operation_status", Size: 1},
		{EPC: 0x90, Name: "on_timer", Size: 1, Enum: map[int]string{0x41: "on", 0x42: "off"}, ReverseEnum: map[string]int{"on": 0x41, "off": 0x42}},
		{EPC: 0xB3, Name: "set_temperature_celsius", Size: 1},
	})
	cache.SetDeviceSpecs(ltDev, []specs.MetricSpec{
		{EPC: 0x80, Name: "operation_status", Size: 1},
		{EPC: 0xB0, Name: "brightness", Size: 1},
	})
	cache.SetDeviceClimate(acDev, &specs.ClimateSpec{TemperatureEPC: 0xB3})
	cache.SetDeviceLight(ltDev, &specs.LightSpec{BrightnessEPC: 0xB0})

	// Test with trailing slash normalized on multi-segment prefix.
	cmd := NewCommander(nil, cache, cfg, "home/iot/echonetgo/")
	rec := &mockReconciler{}
	cmd.SetReconciler(rec)

	// 1. Climate command with multi-segment prefix triggers permissive reconciler (proving prefix & device parsed).
	func() {
		defer func() { _ = recover() }()
		cmd.handleClimateMessage(context.Background(), nil, fakeMessage{
			topic:   "home/iot/echonetgo/ac_living/climate/temperature/set",
			payload: []byte("24"),
		})
	}()
	if !rec.called || rec.dev.Name != "ac_living" {
		t.Fatalf("climate multi-segment prefix failed: called=%v dev=%q", rec.called, rec.dev.Name)
	}

	// 2. Light command with multi-segment prefix.
	rec.called = false
	rec.dev = config.Device{}
	func() {
		defer func() { _ = recover() }()
		cmd.handleLightMessage(context.Background(), nil, fakeMessage{
			topic:   "home/iot/echonetgo/ceiling_light/light/brightness/set",
			payload: []byte("80"),
		})
	}()
	if !rec.called || rec.dev.Name != "ceiling_light" {
		t.Fatalf("light multi-segment prefix failed: called=%v dev=%q", rec.called, rec.dev.Name)
	}

	// 3. Writable switch command with multi-segment prefix.
	rec.called = false
	rec.dev = config.Device{}
	func() {
		defer func() { _ = recover() }()
		cmd.handleWritableMessage(context.Background(), nil, fakeMessage{
			topic:   "home/iot/echonetgo/ac_living/switch/on_timer/set",
			payload: []byte("ON"),
		})
	}()
	if !rec.called || rec.dev.Name != "ac_living" {
		t.Fatalf("writable multi-segment prefix failed: called=%v dev=%q", rec.called, rec.dev.Name)
	}

	// 4. Mismatched prefix is ignored cleanly.
	rec.called = false
	cmd.handleWritableMessage(context.Background(), nil, fakeMessage{
		topic:   "other/prefix/ac_living/switch/on_timer/set",
		payload: []byte("ON"),
	})
	if rec.called {
		t.Fatal("expected mismatched topic prefix to be ignored")
	}
}
