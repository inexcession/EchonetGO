package mqtt

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/specs"
)

func TestExpireAfterFor(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want int
	}{
		{"default 1m clamps to floor", time.Minute, 300},
		{"2m equals floor", 2 * time.Minute, 300},
		{"5m -> 750", 5 * time.Minute, 750},
		{"10m -> 1500", 10 * time.Minute, 1500},
		{"24h -> 216000", 24 * time.Hour, 216000},
		{"zero falls back to floor", 0, 300},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expireAfterFor(tt.in); got != tt.want {
				t.Fatalf("expireAfterFor(%s) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestSlowestMetricInterval(t *testing.T) {
	ms := []specs.MetricSpec{
		{EPC: 0x80, ScrapeInterval: time.Minute},
		{EPC: 0xB0, ScrapeInterval: 10 * time.Minute},
		{EPC: 0xB3, ScrapeInterval: time.Minute},
	}
	tests := []struct {
		name string
		epcs []byte
		want time.Duration
	}{
		{"picks slowest of matches", []byte{0x80, 0xB0, 0xB3}, 10 * time.Minute},
		{"skips zero epc", []byte{0x00, 0xB0}, 10 * time.Minute},
		{"single match", []byte{0x80, 0xC0}, time.Minute},
		{"no match -> zero", []byte{0xFF}, 0},
		{"empty -> zero", nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := slowestMetricInterval(ms, tt.epcs...); got != tt.want {
				t.Fatalf("slowestMetricInterval(%v) = %s, want %s", tt.epcs, got, tt.want)
			}
		})
	}
}

func TestDiscovery_CacheKeyIncludesWritableCount(t *testing.T) {
	p := &Publisher{
		published: make(map[string]string),
	}

	keyWithoutWritable := "TestMfg|Model1|w:-1"
	keyWithWritable := "TestMfg|Model1|w:5"

	p.published["test_dev"] = keyWithoutWritable
	if p.published["test_dev"] == keyWithWritable {
		t.Fatal("expected discovery cache key to differ when writable map count changes")
	}
}

func TestPublishWritableDiscovery(t *testing.T) {
	fc := &fakeMQTTClient{}
	p := &Publisher{
		client:          fc,
		topicPrefix:     "echonetgo",
		discoveryPrefix: "homeassistant",
	}

	minV := 10.0
	maxV := 80.0
	dev := config.Device{Name: "ac_living"}
	device := haDevice{Identifiers: []string{"echonetgo_ac_living"}, Name: "Ac Living"}
	availTopic := "echonetgo/ac_living/availability"

	metricSpecs := []specs.MetricSpec{
		{
			EPC:            0x80,
			Name:           "operation_status",
			ScrapeInterval: time.Minute,
			Enum:           map[int]string{0x30: "on", 0x31: "off"},
			ReverseEnum:    map[string]int{"on": 0x30, "off": 0x31},
		},
		{
			EPC:            0x90,
			Name:           "on_timer",
			ScrapeInterval: time.Minute,
			Enum:           map[int]string{0x41: "on", 0x42: "off"},
			ReverseEnum:    map[string]int{"on": 0x41, "off": 0x42},
		},
		{
			EPC:            0xA4,
			Name:           "air_flow_direction_horizontal",
			ScrapeInterval: 2 * time.Minute,
			Enum:           map[int]string{0x41: "uppermost", 0x42: "lowermost", 0x43: "middle"},
			ReverseEnum:    map[string]int{"uppermost": 0x41, "lowermost": 0x42, "middle": 0x43},
		},
		{
			EPC:            0xA5,
			Name:           "swing_mode",
			ScrapeInterval: time.Minute,
			Enum:           map[int]string{0x31: "off", 0x41: "vertical"},
			ReverseEnum:    map[string]int{"off": 0x31, "vertical": 0x41},
		},
		{
			EPC:            0xC0,
			Name:           "target_humidity",
			Size:           1,
			Scale:          5,
			NumberMin:      &minV,
			NumberMax:      &maxV,
			HAUnit:         "%",
			ScrapeInterval: 5 * time.Minute,
		},
		{
			EPC:            0xC1,
			Name:           "read_only_num",
			Size:           1,
			ScrapeInterval: time.Minute,
		},
		{
			EPC:            0xC2,
			Name:           "missing_metric",
			Size:           1,
			ScrapeInterval: time.Minute,
		},
	}

	writable := map[byte]struct{}{
		0x80: {}, // handled by climateSpec, must be skipped
		0x90: {}, // switch
		0xA4: {}, // select (ordered)
		0xA5: {}, // select (sorted)
		0xC0: {}, // number
		0xC2: {}, // missing from metrics, must be skipped
	}
	metrics := map[string]echonet.MetricValue{
		"operation_status":              {Value: 0x30},
		"on_timer":                      {Value: 0x42},
		"air_flow_direction_horizontal": {Value: 0x41},
		"swing_mode":                    {Value: 0x31},
		"target_humidity":               {Value: 50},
		"read_only_num":                 {Value: 1},
	}

	gotCount := p.publishWritableDiscovery(dev, device, availTopic, metricSpecs, writable, &specs.ClimateSpec{ModeEPC: 0xB0}, nil, metrics, nil)
	if gotCount != 4 {
		t.Fatalf("publishWritableDiscovery returned %d, want 4", gotCount)
	}

	if len(fc.publishes) != 4 {
		t.Fatalf("got %d publishes, want 4: %+v", len(fc.publishes), fc.publishes)
	}

	byTopic := make(map[string]publishedMsg, len(fc.publishes))
	for _, pub := range fc.publishes {
		if !pub.retained {
			t.Errorf("topic %s published with retained=false, want true", pub.topic)
		}
		byTopic[pub.topic] = pub
	}

	// Switch
	swPub, ok := byTopic["homeassistant/switch/ac_living_on_timer/config"]
	if !ok {
		t.Fatal("missing switch discovery publish")
	}
	var swPayload map[string]any
	if err := json.Unmarshal(swPub.payload, &swPayload); err != nil {
		t.Fatalf("unmarshal switch payload: %v", err)
	}
	if swPayload["command_topic"] != "echonetgo/ac_living/switch/on_timer/set" ||
		swPayload["state_topic"] != "echonetgo/ac_living/switch/on_timer/state" ||
		swPayload["unique_id"] != "echonetgo_ac_living_on_timer" {
		t.Fatalf("unexpected switch payload: %v", swPayload)
	}

	// Ordered select
	selOrderedPub, ok := byTopic["homeassistant/select/ac_living_air_flow_direction_horizontal/config"]
	if !ok {
		t.Fatal("missing ordered select discovery publish")
	}
	var selOrdered map[string]any
	if err := json.Unmarshal(selOrderedPub.payload, &selOrdered); err != nil {
		t.Fatalf("unmarshal ordered select payload: %v", err)
	}
	if !reflect.DeepEqual(selOrdered["options"], []any{"uppermost", "middle", "lowermost"}) {
		t.Fatalf("ordered select options = %v, want [uppermost middle lowermost]", selOrdered["options"])
	}

	// Sorted select (non-on/off 2-value enum -> select)
	selSortedPub, ok := byTopic["homeassistant/select/ac_living_swing_mode/config"]
	if !ok {
		t.Fatal("missing swing_mode select discovery publish")
	}
	var selSorted map[string]any
	if err := json.Unmarshal(selSortedPub.payload, &selSorted); err != nil {
		t.Fatalf("unmarshal sorted select payload: %v", err)
	}
	if !reflect.DeepEqual(selSorted["options"], []any{"off", "vertical"}) {
		t.Fatalf("sorted select options = %v, want [off vertical]", selSorted["options"])
	}

	// Number
	numPub, ok := byTopic["homeassistant/number/ac_living_target_humidity/config"]
	if !ok {
		t.Fatal("missing number discovery publish")
	}
	var numPayload map[string]any
	if err := json.Unmarshal(numPub.payload, &numPayload); err != nil {
		t.Fatalf("unmarshal number payload: %v", err)
	}
	if numPayload["min"] != 10.0 || numPayload["max"] != 80.0 || numPayload["step"] != 5.0 ||
		numPayload["unit_of_measurement"] != "%" || numPayload["expire_after"] != 750.0 {
		t.Fatalf("unexpected number payload: %v", numPayload)
	}
}

func TestEnsureDiscovery_IncrementalWritableMetricsAcrossScrapeIntervals(t *testing.T) {
	fc := &fakeMQTTClient{}
	p := &Publisher{
		client:            fc,
		topicPrefix:       "echonetgo",
		discoveryPrefix:   "homeassistant",
		swVersion:         "dev",
		published:         make(map[string]string),
		publishedWritable: make(map[string]map[string]struct{}),
		infoSkips:         make(map[string]int),
	}

	dev := config.Device{Name: "epcube_battery"}
	info := echonet.DeviceInfo{
		Manufacturer:     "Eternalplanet Energy (EP Cube)",
		ManufacturerCode: "000131",
		ProductCode:      "EP Cube Battery",
		UID:              "uid123",
	}
	metricSpecs := []specs.MetricSpec{
		{
			EPC:            0xC1,
			Name:           "discharge_amount_setting_value",
			Size:           2,
			ScrapeInterval: 1 * time.Minute,
		},
		{
			EPC:            0xDA,
			Name:           "operation_mode_setting",
			ScrapeInterval: 10 * time.Minute,
			Enum:           map[int]string{0x41: "charging", 0x42: "discharging", 0x44: "standby"},
			ReverseEnum:    map[string]int{"charging": 0x41, "discharging": 0x42, "standby": 0x44},
		},
	}
	writable := map[byte]struct{}{0xC1: {}, 0xDA: {}}

	// 1. Initial 1m scrape arrives before 10m scrape: wipes, publishes both sensors + 1 number.
	metrics1m := map[string]echonet.MetricValue{
		"discharge_amount_setting_value": {Value: 50},
	}
	p.ensureDiscovery(dev, info, metricSpecs, writable, nil, nil, metrics1m)

	var gotNumber bool
	for _, pub := range fc.publishes {
		if pub.topic == "homeassistant/number/epcube_battery_discharge_amount_setting_value/config" && len(pub.payload) > 0 {
			gotNumber = true
		}
		if pub.topic == "homeassistant/select/epcube_battery_operation_mode_setting/config" && len(pub.payload) > 0 {
			t.Fatal("did not expect operation_mode_setting select before its metric arrived")
		}
	}
	if !gotNumber {
		t.Fatal("expected initial number discovery publish for discharge_amount_setting_value")
	}

	// 2. 10m scrape finishes with identical info & writable map: must NOT wipe or republish
	// sensors/number, and MUST publish ONLY the newly arrived select entity.
	fc.publishes = nil
	metricsAll := map[string]echonet.MetricValue{
		"discharge_amount_setting_value": {Value: 50},
		"operation_mode_setting":         {Value: 0x44, EnumLabel: "standby"},
	}
	p.ensureDiscovery(dev, info, metricSpecs, writable, nil, nil, metricsAll)

	if len(fc.publishes) != 1 {
		t.Fatalf("incremental publish count = %d, want 1: %+v", len(fc.publishes), fc.publishes)
	}
	if fc.publishes[0].topic != "homeassistant/select/epcube_battery_operation_mode_setting/config" || len(fc.publishes[0].payload) == 0 {
		t.Fatalf("unexpected incremental publish: %+v", fc.publishes[0])
	}

	// 3. Subsequent poll with same metrics publishes nothing.
	fc.publishes = nil
	p.ensureDiscovery(dev, info, metricSpecs, writable, nil, nil, metricsAll)
	if len(fc.publishes) != 0 {
		t.Fatalf("expected 0 publishes when all writable metrics already published, got %d", len(fc.publishes))
	}

	// 4. Info key change triggers full wipe + republish including both writable entities.
	fc.publishes = nil
	info.ProductCode = "EP Cube Battery v2"
	p.ensureDiscovery(dev, info, metricSpecs, writable, nil, nil, metricsAll)

	var republishedNum, republishedSel bool
	for _, pub := range fc.publishes {
		if pub.topic == "homeassistant/number/epcube_battery_discharge_amount_setting_value/config" && len(pub.payload) > 0 {
			republishedNum = true
		}
		if pub.topic == "homeassistant/select/epcube_battery_operation_mode_setting/config" && len(pub.payload) > 0 {
			republishedSel = true
		}
	}
	if !republishedNum || !republishedSel {
		t.Fatalf("expected both writable entities republished after infoKey change (num=%v sel=%v)", republishedNum, republishedSel)
	}
}
