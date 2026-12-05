package mqtt

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/poller"
	"github.com/inexcession/echonetgo/internal/specs"
)

func TestFormatNumberPayload(t *testing.T) {
	tests := []struct {
		in   float64
		want string
	}{
		{1000000, "1000000"}, // must not be "1e+06"
		{24.5, "24.5"},
		{0.001, "0.001"},
		{0, "0"},
		{-42.25, "-42.25"},
	}
	for _, tt := range tests {
		if got := formatNumberPayload(tt.in); got != tt.want {
			t.Fatalf("formatNumberPayload(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFriendlyName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"single word", "breaker_box", "Breaker Box"},
		{"multiple words", "epcube_battery", "Epcube Battery"},
		{"already spaced", "ac_av", "Ac Av"},
		{"metric name", "instantaneous_power_w", "Instantaneous Power W"},
		{"temperature", "indoor_temperature_celsius", "Indoor Temperature Celsius"},
		{"two words", "operation_status", "Operation Status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := friendlyName(tt.in)
			if got != tt.want {
				t.Fatalf("friendlyName(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestHaDiscoveryPayload_JSONStructure(t *testing.T) {
	precision := 1
	payload := haDiscoveryPayload{
		Name:                      "Instantaneous Power W",
		UniqueID:                  "echonetgo_breaker_box_instantaneous_power_w",
		StateTopic:                "echonetgo/breaker_box/state",
		ValueTemplate:             "{{ value_json.instantaneous_power_w | default(None) }}",
		DeviceClass:               "power",
		StateClass:                "measurement",
		UnitOfMeasurement:         "W",
		AvailabilityTopic:         "echonetgo/breaker_box/availability",
		ExpireAfter:               300,
		ForceUpdate:               true,
		SuggestedDisplayPrecision: &precision,
		Device: haDevice{
			Identifiers: []string{"echonetgo_breaker_box"},
			Name:        "Breaker Box",
			ViaDevice:   "echonetgo",
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded["device_class"] != "power" {
		t.Fatalf("device_class = %v, want power", decoded["device_class"])
	}
	if decoded["state_class"] != "measurement" {
		t.Fatalf("state_class = %v, want measurement", decoded["state_class"])
	}
	if decoded["unit_of_measurement"] != "W" {
		t.Fatalf("unit_of_measurement = %v, want W", decoded["unit_of_measurement"])
	}
	device, _ := decoded["device"].(map[string]interface{})
	if device == nil {
		t.Fatal("device missing")
	}
	if ids, _ := device["identifiers"].([]interface{}); len(ids) == 0 {
		t.Fatal("device.identifiers empty")
	}
}

func TestHaDiscoveryPayload_EnergySensor(t *testing.T) {
	payload := haDiscoveryPayload{
		Name:              "Cumulative Generation Kwh",
		UniqueID:          "echonetgo_panel_solar_cumulative_generation_kwh",
		StateTopic:        "echonetgo/panel_solar/state",
		ValueTemplate:     "{{ value_json.cumulative_generation_kwh | default(None) }}",
		DeviceClass:       "energy",
		StateClass:        "total_increasing",
		UnitOfMeasurement: "kWh",
		AvailabilityTopic: "echonetgo/panel_solar/availability",
		ExpireAfter:       300,
		ForceUpdate:       true,
		Device: haDevice{
			Identifiers: []string{"echonetgo_panel_solar"},
			Name:        "Panel Solar",
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded["device_class"] != "energy" || decoded["state_class"] != "total_increasing" || decoded["unit_of_measurement"] != "kWh" {
		t.Fatalf("energy sensor: %v", decoded)
	}
}

func TestHaDiscoveryPayload_EnumSensor(t *testing.T) {
	payload := haDiscoveryPayload{
		Name:              "Operation Status",
		UniqueID:          "echonetgo_ac_av_operation_status",
		StateTopic:        "echonetgo/ac_av/state",
		ValueTemplate:     "{{ value_json.operation_status_str | default(value_json.operation_status | default(None)) }}",
		DeviceClass:       "enum",
		AvailabilityTopic: "echonetgo/ac_av/availability",
		ExpireAfter:       300,
		ForceUpdate:       true,
		Options:           []string{"on", "off"},
		Device: haDevice{
			Identifiers: []string{"echonetgo_ac_av"},
			Name:        "Ac Av",
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded["device_class"] != "enum" {
		t.Fatalf("device_class = %v, want enum", decoded["device_class"])
	}
	opts, _ := decoded["options"].([]interface{})
	if len(opts) != 2 || opts[0] != "on" || opts[1] != "off" {
		t.Fatalf("options = %v, want [on off]", opts)
	}
}

func TestStatePayloadWithEnumLabels(t *testing.T) {
	state := map[string]interface{}{
		"operation_status":           0x30,
		"operation_status_str":       "on",
		"indoor_temperature_celsius": 24.5,
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded["operation_status_str"] != "on" {
		t.Fatalf("operation_status_str = %v, want on", decoded["operation_status_str"])
	}
	if decoded["indoor_temperature_celsius"] != 24.5 {
		t.Fatalf("indoor_temperature_celsius = %v", decoded["indoor_temperature_celsius"])
	}
}

func TestWritableEntityType(t *testing.T) {
	tests := []struct {
		name string
		ms   specs.MetricSpec
		want string
	}{
		{"on/off enum -> switch", specs.MetricSpec{
			Enum:        map[int]string{0x30: "on", 0x31: "off"},
			ReverseEnum: map[string]int{"on": 0x30, "off": 0x31},
		}, "switch"},
		{"multi enum -> select", specs.MetricSpec{
			Enum:        map[int]string{0x41: "auto", 0x42: "cool", 0x43: "heat"},
			ReverseEnum: map[string]int{"auto": 0x41, "cool": 0x42, "heat": 0x43},
		}, "select"},
		{"no enum -> number", specs.MetricSpec{Scale: 1, Type: "gauge"}, "number"},
		{"exclude_set -> empty", specs.MetricSpec{ExcludeSet: true, Enum: map[int]string{0x30: "on", 0x31: "off"}, ReverseEnum: map[string]int{"on": 0x30, "off": 0x31}}, ""},
		{"two enum but not on/off -> select", specs.MetricSpec{
			Enum:        map[int]string{0x41: "fault", 0x42: "no_fault"},
			ReverseEnum: map[string]int{"fault": 0x41, "no_fault": 0x42},
		}, "select"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := specs.WritableEntityType(tt.ms)
			if got != tt.want {
				t.Fatalf("WritableEntityType() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsClimateEPC(t *testing.T) {
	cl := &specs.ClimateSpec{ModeEPC: 0xB0, TemperatureEPC: 0xB3, CurrentTemperatureEPC: 0xBB, FanModeEPC: 0xA0}
	tests := []struct {
		epc  byte
		cl   *specs.ClimateSpec
		want bool
	}{
		{0x80, cl, true},
		{0xB0, cl, true},
		{0xB3, cl, true},
		{0xBB, cl, true},
		{0xA0, cl, true},
		{0x88, cl, false},
		{0x80, nil, false},
	}
	for _, tt := range tests {
		got := tt.cl.HandlesEPC(tt.epc)
		if got != tt.want {
			t.Errorf("cl.HandlesEPC(0x%02x) = %v, want %v", tt.epc, got, tt.want)
		}
	}
}

func TestIsLightEPC(t *testing.T) {
	lt := &specs.LightSpec{BrightnessEPC: 0xB0, ColorSettingEPC: 0xB1}
	tests := []struct {
		epc  byte
		lt   *specs.LightSpec
		want bool
	}{
		{0x80, lt, true},
		{0xB0, lt, true},
		{0xB1, lt, true},
		{0x88, lt, false},
		{0xB3, lt, false},
		{0x80, nil, false},
	}
	for _, tt := range tests {
		got := tt.lt.HandlesEPC(tt.epc)
		if got != tt.want {
			t.Errorf("lt.HandlesEPC(0x%02x) = %v, want %v", tt.epc, got, tt.want)
		}
	}
}

func TestIsLightEPC_WithScenes(t *testing.T) {
	lt := &specs.LightSpec{BrightnessEPC: 0xB0, SceneEPC: 0xC0, MaxScenes: 16}
	if !lt.HandlesEPC(0xC0) {
		t.Error("lt.HandlesEPC(0xC0) = false, want true for SceneEPC")
	}
	if lt.HandlesEPC(0xC1) {
		t.Error("lt.HandlesEPC(0xC1) = true, want false (max_scene is read-only, not claimed)")
	}
}

func TestHaLightDiscoveryPayload_JSONStructure(t *testing.T) {
	payload := haLightDiscoveryPayload{
		Name:                   nil,
		UniqueID:               "echonetgo_living_room_light",
		CommandTopic:           "echonetgo/living_room/light/power/set",
		StateTopic:             "echonetgo/living_room/light/power/state",
		BrightnessCommandTopic: "echonetgo/living_room/light/brightness/set",
		BrightnessStateTopic:   "echonetgo/living_room/light/brightness/state",
		BrightnessScale:        100,
		EffectCommandTopic:     "echonetgo/living_room/light/effect/set",
		EffectStateTopic:       "echonetgo/living_room/light/effect/state",
		EffectList:             []string{"daylight_color", "daylight_white", "incandescent_lamp_color", "white"},
		AvailabilityTopic:      "echonetgo/living_room/availability",
		ExpireAfter:            300,
		Device: haDevice{
			Identifiers: []string{"echonetgo_living_room"},
			Name:        "Living Room",
			ViaDevice:   "echonetgo",
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded["command_topic"] != "echonetgo/living_room/light/power/set" {
		t.Fatalf("command_topic = %v", decoded["command_topic"])
	}
	if decoded["brightness_scale"] != float64(100) {
		t.Fatalf("brightness_scale = %v, want 100", decoded["brightness_scale"])
	}
	effects, _ := decoded["effect_list"].([]interface{})
	if len(effects) != 4 {
		t.Fatalf("effect_list len = %d, want 4", len(effects))
	}
	device, _ := decoded["device"].(map[string]interface{})
	if device == nil {
		t.Fatal("device missing")
	}
	if nameVal, exists := decoded["name"]; !exists || nameVal != nil {
		t.Fatalf("name = %v (exists=%v), want explicit null", nameVal, exists)
	}
}

func TestClimateModesList(t *testing.T) {
	i41, i42, i43 := 0x41, 0x42, 0x43
	modes := map[string]*int{"off": nil, "auto": &i41, "cool": &i42, "heat": &i43}
	got := climateModesList(modes)
	want := []string{"off", "auto", "cool", "heat"}
	if len(got) != len(want) {
		t.Fatalf("climateModesList() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("climateModesList()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFanModesFromSpec(t *testing.T) {
	ms := []specs.MetricSpec{
		{
			EPC:  0xA0,
			Name: "fan_mode",
			ReverseEnum: map[string]int{
				"auto":    0x41,
				"level_1": 0x31,
				"level_2": 0x32,
			},
		},
	}

	t.Run("DefaultLevels", func(t *testing.T) {
		cl := &specs.ClimateSpec{FanModeEPC: 0xA0}
		got := fanModesFromSpec(ms, cl)
		want := []string{"auto", "level_1", "level_2"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("CustomModes", func(t *testing.T) {
		cl := &specs.ClimateSpec{
			FanModeEPC: 0xA0,
			FanModes:   []string{"auto", "quiet", "high"},
		}
		got := fanModesFromSpec(ms, cl)
		want := []string{"auto", "quiet", "high"}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("NilClimate", func(t *testing.T) {
		got := fanModesFromSpec(ms, nil)
		if got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})
}

type fakeToken struct {
	pahomqtt.Token
	err error
}

func (fakeToken) WaitTimeout(time.Duration) bool { return true }
func (t fakeToken) Error() error                 { return t.err }

type publishedMsg struct {
	topic    string
	retained bool
	payload  []byte
}

type fakeMQTTClient struct {
	pahomqtt.Client
	mu        sync.Mutex
	publishes []publishedMsg
	failNext  bool
	connected bool
}

func (f *fakeMQTTClient) IsConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeMQTTClient) Publish(topic string, _ byte, retained bool, payload interface{}) pahomqtt.Token {
	var data []byte
	switch v := payload.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = append([]byte(nil), v...)
	}
	f.mu.Lock()
	f.publishes = append(f.publishes, publishedMsg{topic: topic, retained: retained, payload: data})
	shouldFail := f.failNext
	f.mu.Unlock()
	if shouldFail {
		return fakeToken{err: fmt.Errorf("broker unavailable")}
	}
	return fakeToken{}
}

func (f *fakeMQTTClient) byTopic() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.publishes))
	for _, p := range f.publishes {
		out[p.topic] = string(p.payload)
	}
	return out
}

func TestPublishClimateState(t *testing.T) {
	i41, i42 := 0x41, 0x42
	cl := &specs.ClimateSpec{
		ModeEPC:               0xB0,
		TemperatureEPC:        0xB3,
		CurrentTemperatureEPC: 0xBB,
		FanModeEPC:            0xA0,
		Modes:                 map[string]*int{"off": nil, "auto": &i41, "cool": &i42},
	}
	metricSpecs := []specs.MetricSpec{
		{EPC: 0x80, Name: "operation_status"},
		{EPC: 0xB0, Name: "operation_mode"},
		{EPC: 0xB3, Name: "set_temperature"},
		{EPC: 0xBB, Name: "indoor_temperature"},
		{EPC: 0xA0, Name: "fan_mode"},
	}
	dev := config.Device{Name: "ac_test"}

	t.Run("PowerOffOverridesMode", func(t *testing.T) {
		fc := &fakeMQTTClient{}
		p := &Publisher{client: fc, topicPrefix: "echonetgo"}
		metrics := map[string]echonet.MetricValue{
			"operation_status":   {Value: 0x31},
			"operation_mode":     {Value: 0x42},
			"set_temperature":    {Value: 24},
			"indoor_temperature": {Value: 26},
			"fan_mode":           {Value: 0x41, EnumLabel: "auto"},
		}
		p.publishClimateState(dev, metrics, metricSpecs, cl)
		got := fc.byTopic()
		if got["echonetgo/ac_test/climate/mode/state"] != "off" {
			t.Fatalf("mode = %q, want off", got["echonetgo/ac_test/climate/mode/state"])
		}
		if got["echonetgo/ac_test/climate/temperature/state"] != "24" {
			t.Fatalf("temperature = %q, want 24", got["echonetgo/ac_test/climate/temperature/state"])
		}
		if got["echonetgo/ac_test/climate/current_temperature"] != "26" {
			t.Fatalf("current_temperature = %q, want 26", got["echonetgo/ac_test/climate/current_temperature"])
		}
		if got["echonetgo/ac_test/climate/fan_mode/state"] != "auto" {
			t.Fatalf("fan_mode = %q, want auto", got["echonetgo/ac_test/climate/fan_mode/state"])
		}
	})

	t.Run("PowerOnResolvesMode", func(t *testing.T) {
		fc := &fakeMQTTClient{}
		p := &Publisher{client: fc, topicPrefix: "echonetgo"}
		metrics := map[string]echonet.MetricValue{
			"operation_status": {Value: 0x30},
			"operation_mode":   {Value: 0x42},
		}
		p.publishClimateState(dev, metrics, metricSpecs, cl)
		got := fc.byTopic()
		if got["echonetgo/ac_test/climate/mode/state"] != "cool" {
			t.Fatalf("mode = %q, want cool", got["echonetgo/ac_test/climate/mode/state"])
		}
	})

	t.Run("UnknownRawModeLeftUnpublished", func(t *testing.T) {
		fc := &fakeMQTTClient{}
		p := &Publisher{client: fc, topicPrefix: "echonetgo"}
		metrics := map[string]echonet.MetricValue{
			"operation_status": {Value: 0x30},
			"operation_mode":   {Value: 0x99},
		}
		p.publishClimateState(dev, metrics, metricSpecs, cl)
		got := fc.byTopic()
		if _, ok := got["echonetgo/ac_test/climate/mode/state"]; ok {
			t.Fatalf("expected unknown raw mode to be unpublished, got %q", got["echonetgo/ac_test/climate/mode/state"])
		}
	})
}

func TestPublishLightState(t *testing.T) {
	dev := config.Device{Name: "light_test"}

	t.Run("ColorSettingEffect", func(t *testing.T) {
		fc := &fakeMQTTClient{}
		p := &Publisher{client: fc, topicPrefix: "echonetgo"}
		lt := &specs.LightSpec{
			BrightnessEPC:   0xB0,
			ColorSettingEPC: 0xB1,
			ColorSettings:   map[string]int{"white": 0x42},
		}
		metricSpecs := []specs.MetricSpec{
			{EPC: 0x80, Name: "operation_status"},
			{EPC: 0xB0, Name: "brightness"},
			{EPC: 0xB1, Name: "color_setting"},
		}
		metrics := map[string]echonet.MetricValue{
			"operation_status": {Value: 0x30},
			"brightness":       {Value: 75},
			"color_setting":    {Value: 0x42, EnumLabel: "white"},
		}
		p.publishLightState(dev, metrics, metricSpecs, lt)
		got := fc.byTopic()
		if got["echonetgo/light_test/light/power/state"] != "ON" {
			t.Fatalf("power = %q, want ON", got["echonetgo/light_test/light/power/state"])
		}
		if got["echonetgo/light_test/light/brightness/state"] != "75" {
			t.Fatalf("brightness = %q, want 75", got["echonetgo/light_test/light/brightness/state"])
		}
		if got["echonetgo/light_test/light/effect/state"] != "white" {
			t.Fatalf("effect = %q, want white", got["echonetgo/light_test/light/effect/state"])
		}
	})

	t.Run("SceneEffectAndPowerOff", func(t *testing.T) {
		fc := &fakeMQTTClient{}
		p := &Publisher{client: fc, topicPrefix: "echonetgo"}
		lt := &specs.LightSpec{
			SceneEPC:  0xC0,
			MaxScenes: 4,
		}
		metricSpecs := []specs.MetricSpec{
			{EPC: 0x80, Name: "operation_status"},
			{EPC: 0xC0, Name: "scene"},
		}
		metrics := map[string]echonet.MetricValue{
			"operation_status": {Value: 0x31},
			"scene":            {Value: 3},
		}
		p.publishLightState(dev, metrics, metricSpecs, lt)
		got := fc.byTopic()
		if got["echonetgo/light_test/light/power/state"] != "OFF" {
			t.Fatalf("power = %q, want OFF", got["echonetgo/light_test/light/power/state"])
		}
		if got["echonetgo/light_test/light/effect/state"] != "scene_3" {
			t.Fatalf("effect = %q, want scene_3", got["echonetgo/light_test/light/effect/state"])
		}
	})
}

func TestPublishWritableState_Switch(t *testing.T) {
	dev := config.Device{Name: "sw_dev"}
	ms := []specs.MetricSpec{{
		EPC:         0x90,
		Name:        "timer_switch",
		Enum:        map[int]string{0x41: "on", 0x42: "off"},
		ReverseEnum: map[string]int{"on": 0x41, "off": 0x42},
	}}
	writable := map[byte]struct{}{0x90: {}}

	cases := []struct {
		name string
		mv   echonet.MetricValue
		want string
	}{
		{"enum on", echonet.MetricValue{Value: 0x41, EnumLabel: "on"}, "ON"},
		{"enum off", echonet.MetricValue{Value: 0x42, EnumLabel: "off"}, "OFF"},
		{"enum custom", echonet.MetricValue{Value: 0x43, EnumLabel: "eco"}, "eco"},
		{"numeric nonzero", echonet.MetricValue{Value: 1}, "ON"},
		{"numeric zero", echonet.MetricValue{Value: 0}, "OFF"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeMQTTClient{}
			p := &Publisher{client: fc, topicPrefix: "echonetgo"}
			p.publishWritableState(dev, map[string]echonet.MetricValue{"timer_switch": tc.mv}, ms, writable, nil, nil)
			got := fc.byTopic()["echonetgo/sw_dev/switch/timer_switch/state"]
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildClientOptions_ConfiguresLWT(t *testing.T) {
	opts := buildClientOptions(config.MQTTConfig{
		Broker:      "tcp://192.0.2.10:1883",
		TopicPrefix: "home/iot/echonetgo/",
	}, nil)
	if !opts.WillEnabled {
		t.Fatal("expected WillEnabled=true")
	}
	if opts.WillTopic != "home/iot/echonetgo/bridge/availability" {
		t.Fatalf("WillTopic = %q, want home/iot/echonetgo/bridge/availability", opts.WillTopic)
	}
	if string(opts.WillPayload) != "offline" {
		t.Fatalf("WillPayload = %q, want offline", string(opts.WillPayload))
	}
	if !opts.WillRetained || opts.WillQos != qos {
		t.Fatalf("WillRetained=%v WillQos=%d, want true and %d", opts.WillRetained, opts.WillQos, qos)
	}
}

func TestPublisher_HandleConnectResetsDiscoveryAndRequeuesLastStates(t *testing.T) {
	fc := &fakeMQTTClient{}
	p := newTestPublisher()
	p.client = fc
	p.topicPrefix = "echonetgo"
	p.discoveryPrefix = "homeassistant"
	p.published["devA"] = "old|key|w:0"
	p.publishedWritable = map[string]map[string]struct{}{
		"devA": {"timer": {}},
	}

	p.EnqueueDeviceState(dstate("devA", 42))
	// Drain initial queued item before simulating reconnect.
	p.publishFn = func(st poller.DeviceState) {}
	p.drainPending()

	cbDone := make(chan struct{})
	p.RegisterOnConnect(func(pahomqtt.Client) { close(cbDone) })

	requeued := make(chan poller.DeviceState, 1)
	p.publishFn = func(st poller.DeviceState) { requeued <- st }
	p.handleConnect(fc)

	p.mu.Lock()
	pubLen := len(p.published)
	writLen := len(p.publishedWritable)
	p.mu.Unlock()
	if pubLen != 0 || writLen != 0 {
		t.Fatalf("expected discovery caches reset on connect, got published=%d writable=%d", pubLen, writLen)
	}

	select {
	case <-cbDone:
	case <-time.After(time.Second):
		t.Fatal("onConnect callback not invoked")
	}

	p.drainPending()
	select {
	case st := <-requeued:
		if st.Device.Name != "devA" || st.Metrics["m"].Value != 42 {
			t.Fatalf("unexpected requeued state: %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatal("expected last state to be re-enqueued on reconnect")
	}
}

func TestReconnectRejectsStaleDiscoveryAndPreservesPendingState(t *testing.T) {
	p := newTestPublisher()
	gen := p.connectGen
	p.resetDiscovery()
	p.commitDiscovery(gen, "meter", "old", map[string]struct{}{"old": {}})
	if len(p.published) != 0 || len(p.publishedWritable) != 0 {
		t.Fatal("previous connection restored stale discovery")
	}
	p.EnqueueDeviceState(dstate("meter", 42))
	p.lastStates["meter"] = dstate("meter", 1)
	p.requeueLastStates()
	if p.pending["meter"].Metrics["m"].Value != 42 || p.lastStates["meter"].Metrics["m"].Value != 1 {
		t.Fatal("replay changed a pending or cached state")
	}
}
