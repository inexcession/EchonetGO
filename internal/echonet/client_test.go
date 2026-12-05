package echonet

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/inexcession/echonetgo/internal/specs"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestParseInteger(t *testing.T) {
	t.Run("unsigned", func(t *testing.T) {
		got, err := parseInteger([]byte{0x01, 0x00}, false)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if got != 256 {
			t.Fatalf("value = %d, want 256", got)
		}
	})

	t.Run("signed positive", func(t *testing.T) {
		got, err := parseInteger([]byte{0x7F}, true)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if got != 127 {
			t.Fatalf("value = %d, want 127", got)
		}
	})

	t.Run("signed negative", func(t *testing.T) {
		got, err := parseInteger([]byte{0xFF, 0x9C}, true)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if got != -100 {
			t.Fatalf("value = %d, want -100", got)
		}
	})

	t.Run("empty payload", func(t *testing.T) {
		_, err := parseInteger(nil, false)
		if err == nil {
			t.Fatalf("parseInteger() expected error, got nil")
		}
	})

	t.Run("full unsigned 4-byte range", func(t *testing.T) {
		// 0xFFFFFFFF overflows int32 but must round-trip through int64 unsigned.
		got, err := parseInteger([]byte{0xFF, 0xFF, 0xFF, 0xFF}, false)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if got != 4294967295 {
			t.Fatalf("value = %d, want 4294967295", got)
		}
	})

	t.Run("signed 4-byte negative", func(t *testing.T) {
		got, err := parseInteger([]byte{0xFF, 0xFF, 0xFF, 0xFF}, true)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if got != -1 {
			t.Fatalf("value = %d, want -1", got)
		}
	})

	t.Run("over-wide payload rejected", func(t *testing.T) {
		_, err := parseInteger(make([]byte, maxIntegerBytes+1), false)
		if err == nil {
			t.Fatalf("parseInteger() expected error for over-wide payload, got nil")
		}
	})
}

func TestIsTimeoutError(t *testing.T) {
	t.Run("net timeout error", func(t *testing.T) {
		if !isTimeoutError(timeoutErr{}) {
			t.Fatalf("expected timeoutErr to be detected as timeout")
		}
	})

	t.Run("non timeout error", func(t *testing.T) {
		if isTimeoutError(errors.New("permission denied")) {
			t.Fatalf("did not expect non-timeout error to be detected as timeout")
		}
	})
}

func TestParseEDTWithReason(t *testing.T) {
	t.Run("auto-sized signed metric", func(t *testing.T) {
		m := specs.MetricSpec{
			Name:   "temperature",
			Size:   0,
			Signed: true,
			Scale:  0.1,
		}
		got, ok, reason := parseEDTWithReason([]byte{0xFF, 0x9C}, m)
		if !ok {
			t.Fatalf("parseEDTWithReason() not ok, reason=%q", reason)
		}
		if got != -10 {
			t.Fatalf("value = %v, want -10", got)
		}
	})

	t.Run("invalid sentinel", func(t *testing.T) {
		invalid := 0x7FFF
		m := specs.MetricSpec{
			Name:    "room_temp",
			Size:    2,
			Scale:   1,
			Invalid: &invalid,
		}
		_, ok, reason := parseEDTWithReason([]byte{0x7F, 0xFF}, m)
		if ok {
			t.Fatalf("parseEDTWithReason() expected !ok")
		}
		if !strings.Contains(reason, "invalid sentinel") {
			t.Fatalf("reason = %q, want invalid sentinel", reason)
		}
	})

	t.Run("short payload", func(t *testing.T) {
		m := specs.MetricSpec{
			Name:  "power",
			Size:  4,
			Scale: 1,
		}
		_, ok, reason := parseEDTWithReason([]byte{0x00, 0x10}, m)
		if ok {
			t.Fatalf("parseEDTWithReason() expected !ok")
		}
		if !strings.Contains(reason, "EDT too short") {
			t.Fatalf("reason = %q, want short payload error", reason)
		}
	})
}

func TestParseGetRes(t *testing.T) {
	t.Run("valid response", func(t *testing.T) {
		frame := []byte{
			0x10, 0x81,
			0x12, 0x34, // TID
			0x01, 0x30, 0x01, // SEOJ
			0x05, 0xFF, 0x01, // DEOJ
			0x72,             // ESV Get_Res
			0x02,             // OPC
			0x80, 0x01, 0x30, // EPC 0x80 -> 0x30
			0xB3, 0x01, 0x19, // EPC 0xB3 -> 0x19
		}
		tid, props, err := ParseGetRes(frame)
		if err != nil {
			t.Fatalf("ParseGetRes() error = %v", err)
		}
		if tid != 0x1234 {
			t.Fatalf("tid = 0x%04x, want 0x1234", tid)
		}
		if len(props) != 2 {
			t.Fatalf("len(props) = %d, want 2", len(props))
		}
		if props[0].EPC != 0x80 || props[1].EPC != 0xB3 {
			t.Fatalf("unexpected EPCs: %#v", props)
		}
	})

	t.Run("wrong esv returns ESVError", func(t *testing.T) {
		frame := []byte{
			0x10, 0x81,
			0x00, 0x01,
			0x01, 0x30, 0x01,
			0x05, 0xFF, 0x01,
			0x71, // not Get_Res
			0x00,
		}
		_, _, err := ParseGetRes(frame)
		if err == nil {
			t.Fatalf("ParseGetRes() expected error, got nil")
		}
		var esvErr *ESVError
		if !errors.As(err, &esvErr) {
			t.Fatalf("error type = %T, want *ESVError", err)
		}
		if esvErr.ESV != 0x71 {
			t.Fatalf("ESV = 0x%02x, want 0x71", esvErr.ESV)
		}
		if !strings.Contains(err.Error(), "unexpected ESV") {
			t.Fatalf("error = %q, want 'unexpected ESV' substring", err)
		}
	})
}

func TestParseSetRes(t *testing.T) {
	t.Run("valid Set_Res", func(t *testing.T) {
		frame := []byte{
			0x10, 0x81,
			0x00, 0x01,
			0x01, 0x30, 0x01,
			0x05, 0xFF, 0x01,
			0x71,       // Set_Res
			0x01,       // OPC=1
			0x80, 0x00, // EPC=0x80, PDC=0
		}
		tid, props, err := ParseSetRes(frame)
		if err != nil {
			t.Fatalf("ParseSetRes() error = %v", err)
		}
		if tid != 1 {
			t.Fatalf("tid = %+v, want 1", tid)
		}
		if len(props) != 1 {
			t.Fatalf("len(props) = %d, want 1", len(props))
		}
		if props[0].EPC != 0x80 {
			t.Fatalf("unexpected EPC: 0x%02x", props[0].EPC)
		}
	})

	t.Run("SetC_SNA returns ESVError", func(t *testing.T) {
		frame := []byte{
			0x10, 0x81,
			0x00, 0x01,
			0x01, 0x30, 0x01,
			0x05, 0xFF, 0x01,
			0x51, // SetC_SNA
			0x01,
			0x80, 0x00,
		}
		_, _, err := ParseSetRes(frame)
		if err == nil {
			t.Fatal("ParseSetRes() expected error for SNA, got nil")
		}
		var esvErr *ESVError
		if !errors.As(err, &esvErr) {
			t.Fatalf("error type = %T, want *ESVError", err)
		}
		if esvErr.ESV != 0x51 {
			t.Fatalf("ESV = 0x%02x, want 0x51", esvErr.ESV)
		}
	})
}

func TestSetIRequest(t *testing.T) {
	eoj := [3]byte{0x01, 0x30, 0x01}
	edt := []byte{0x30}
	frame := SetIRequest(0x0001, eoj, 0x80, edt)

	// Verify header
	if frame[0] != 0x10 || frame[1] != 0x81 {
		t.Fatalf("EHD = %02x %02x, want 10 81", frame[0], frame[1])
	}
	// Verify TID
	if frame[2] != 0x00 || frame[3] != 0x01 {
		t.Fatalf("TID = %02x%02x, want 0001", frame[2], frame[3])
	}
	// Verify SEOJ (controller)
	if frame[4] != 0x05 || frame[5] != 0xFF || frame[6] != 0x01 {
		t.Fatalf("SEOJ = %02x%02x%02x, want 05FF01", frame[4], frame[5], frame[6])
	}
	// Verify DEOJ
	if frame[7] != 0x01 || frame[8] != 0x30 || frame[9] != 0x01 {
		t.Fatalf("DEOJ = %02x%02x%02x, want 013001", frame[7], frame[8], frame[9])
	}
	// Verify ESV = SetI (0x60)
	if frame[10] != 0x60 {
		t.Fatalf("ESV = 0x%02x, want 0x60 (SetI)", frame[10])
	}
	// Verify OPC=1, EPC=0x80, PDC=1, EDT=0x30
	if frame[11] != 0x01 {
		t.Fatalf("OPC = %d, want 1", frame[11])
	}
	if frame[12] != 0x80 {
		t.Fatalf("EPC = 0x%02x, want 0x80", frame[12])
	}
	if frame[13] != 0x01 {
		t.Fatalf("PDC = %d, want 1", frame[13])
	}
	if frame[14] != 0x30 {
		t.Fatalf("EDT = 0x%02x, want 0x30", frame[14])
	}
	if len(frame) != 15 {
		t.Fatalf("frame length = %d, want 15", len(frame))
	}
}

func TestSetISNA(t *testing.T) {
	frame := []byte{
		0x10, 0x81,
		0x00, 0x01,
		0x01, 0x30, 0x01,
		0x05, 0xFF, 0x01,
		0x50, // SetI_SNA
		0x01,
		0x80, 0x01, 0x30,
	}
	_, esv, _, err := parseFrame(frame)
	if err != nil {
		t.Fatalf("parseFrame() error = %v", err)
	}
	if esv != 0x50 {
		t.Fatalf("ESV = 0x%02x, want 0x50", esv)
	}
	esvErr := &ESVError{ESV: esv}
	if !isSetISNA(esvErr) {
		t.Fatal("isSetISNA() = false, want true")
	}
	if isSetSNA(esvErr) {
		t.Fatal("isSetSNA() = true for SetI_SNA, want false")
	}
}

func TestDecodePropertyMap(t *testing.T) {
	t.Run("short list format", func(t *testing.T) {
		got := decodePropertyMap([]byte{0x02, 0x80, 0xB3})
		if _, ok := got[0x80]; !ok {
			t.Fatalf("expected EPC 0x80 in map")
		}
		if _, ok := got[0xB3]; !ok {
			t.Fatalf("expected EPC 0xB3 in map")
		}
	})

	t.Run("bitmap format", func(t *testing.T) {
		edt := make([]byte, 17)
		edt[0] = 0x01
		edt[1] = 0x01 // bit0 set => EPC 0x80
		got := decodePropertyMap(edt)
		if _, ok := got[0x80]; !ok {
			t.Fatalf("expected EPC 0x80 in bitmap map")
		}
	})
}

func TestParsePropsToMetrics(t *testing.T) {
	props := []Property{
		{EPC: 0xE0, PDC: 2, EDT: []byte{0x00, 0x64}},
	}
	metrics := []specs.MetricSpec{
		{EPC: 0xE0, Name: "generated_power", Size: 2, Scale: 0.1, Type: "gauge"},
		{EPC: 0xE1, Name: "missing_metric", Size: 2, Scale: 1, Type: "gauge"},
	}

	out := ParsePropsToMetrics(props, metrics)
	if len(out) != 1 {
		t.Fatalf("len(out) = %d, want 1", len(out))
	}
	got, ok := out["generated_power"]
	if !ok {
		t.Fatalf("expected generated_power metric")
	}
	if got.Value != 10 {
		t.Fatalf("generated_power = %v, want 10", got.Value)
	}
	if got.EnumLabel != "" {
		t.Fatalf("non-enum metric EnumLabel = %q, want empty", got.EnumLabel)
	}
	if _, exists := out["missing_metric"]; exists {
		t.Fatalf("did not expect missing_metric in output")
	}
}

func TestParsePropsToMetrics_EnumLabel(t *testing.T) {
	props := []Property{
		{EPC: 0x80, PDC: 1, EDT: []byte{0x30}}, // 0x30 = ON
		{EPC: 0xB0, PDC: 1, EDT: []byte{0x42}}, // 0x42 = cool
	}
	metrics := []specs.MetricSpec{
		{
			EPC: 0x80, Name: "operation_status", Size: 1, Scale: 1, Type: "gauge",
			Enum: map[int]string{0x30: "on", 0x31: "off"},
		},
		{
			EPC: 0xB0, Name: "operation_mode", Size: 1, Scale: 1, Type: "gauge",
			Enum: map[int]string{0x41: "auto", 0x42: "cool", 0x43: "heat"},
		},
	}

	out := ParsePropsToMetrics(props, metrics)
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2", len(out))
	}
	if got := out["operation_status"].EnumLabel; got != "on" {
		t.Fatalf("operation_status EnumLabel = %q, want on", got)
	}
	if got := out["operation_mode"].EnumLabel; got != "cool" {
		t.Fatalf("operation_mode EnumLabel = %q, want cool", got)
	}
	// Value is still the raw number
	if out["operation_status"].Value != 0x30 {
		t.Fatalf("operation_status Value = %v, want 48 (0x30)", out["operation_status"].Value)
	}
}

func TestIsGetSNA(t *testing.T) {
	t.Run("ESV 0x52 is Get_SNA", func(t *testing.T) {
		err := &ESVError{ESV: 0x52}
		if !isGetSNA(err) {
			t.Fatal("expected isGetSNA to return true for ESV 0x52")
		}
	})

	t.Run("other ESV is not Get_SNA", func(t *testing.T) {
		err := &ESVError{ESV: 0x71}
		if isGetSNA(err) {
			t.Fatal("expected isGetSNA to return false for ESV 0x71")
		}
	})

	t.Run("non-ESVError is not Get_SNA", func(t *testing.T) {
		if isGetSNA(errors.New("some other error")) {
			t.Fatal("expected isGetSNA to return false for non-ESVError")
		}
	})

	t.Run("wrapped ESVError is detected", func(t *testing.T) {
		inner := &ESVError{ESV: 0x52}
		err := fmt.Errorf("wrapped: %w", inner)
		if !isGetSNA(err) {
			t.Fatal("expected isGetSNA to return true for wrapped ESV 0x52")
		}
	})

	t.Run("nil error", func(t *testing.T) {
		if isGetSNA(nil) {
			t.Fatal("expected isGetSNA to return false for nil")
		}
	})
}

func TestIsSetSNA(t *testing.T) {
	t.Run("ESV 0x51 is Set_SNA", func(t *testing.T) {
		err := &ESVError{ESV: 0x51}
		if !isSetSNA(err) {
			t.Fatal("expected isSetSNA to return true for ESV 0x51")
		}
	})

	t.Run("other ESV is not Set_SNA", func(t *testing.T) {
		err := &ESVError{ESV: 0x71}
		if isSetSNA(err) {
			t.Fatal("expected isSetSNA to return false for ESV 0x71")
		}
	})

	t.Run("wrapped ESVError is detected", func(t *testing.T) {
		inner := &ESVError{ESV: 0x51}
		err := fmt.Errorf("wrapped: %w", inner)
		if !isSetSNA(err) {
			t.Fatal("expected isSetSNA to return true for wrapped ESV 0x51")
		}
	})
}

func TestNextTIDIsMonotonic(t *testing.T) {
	tr := NewTransport(false)
	a := tr.NextTID()
	b := tr.NextTID()
	if b != a+1 {
		t.Fatalf("expected sequential TIDs: got %d then %d", a, b)
	}
}

func TestEncodeValueToEDT(t *testing.T) {
	t.Run("enum 1-byte", func(t *testing.T) {
		m := specs.MetricSpec{
			Name: "operation_mode", Size: 1, Scale: 1, Type: "gauge",
			Enum:        map[int]string{0x41: "auto", 0x42: "cool"},
			ReverseEnum: map[string]int{"auto": 0x41, "cool": 0x42},
		}
		got, err := EncodeValueToEDT(0x42, m)
		if err != nil {
			t.Fatalf("EncodeValueToEDT() error = %v", err)
		}
		if len(got) != 1 || got[0] != 0x42 {
			t.Fatalf("got %v, want [0x42]", got)
		}
	})
	t.Run("numeric with scale", func(t *testing.T) {
		m := specs.MetricSpec{
			Name: "set_temperature_celsius", Size: 1, Scale: 1, Type: "gauge",
		}
		got, err := EncodeValueToEDT(26, m)
		if err != nil {
			t.Fatalf("EncodeValueToEDT() error = %v", err)
		}
		if len(got) != 1 || got[0] != 26 {
			t.Fatalf("got %v, want [26]", got)
		}
	})
	t.Run("size 0 returns error", func(t *testing.T) {
		m := specs.MetricSpec{Name: "auto", Size: 0, Type: "gauge"}
		_, err := EncodeValueToEDT(1, m)
		if err == nil {
			t.Fatal("EncodeValueToEDT() expected error for size 0")
		}
		if !strings.Contains(err.Error(), "size 0") {
			t.Fatalf("error = %q, want mention of size 0", err.Error())
		}
	})
	t.Run("2-byte big-endian", func(t *testing.T) {
		m := specs.MetricSpec{Name: "word", Size: 2, Scale: 1, Type: "gauge"}
		got, err := EncodeValueToEDT(256, m)
		if err != nil {
			t.Fatalf("EncodeValueToEDT() error = %v", err)
		}
		if len(got) != 2 || got[0] != 0x01 || got[1] != 0x00 {
			t.Fatalf("got %v, want [0x01 0x00]", got)
		}
	})
	t.Run("signed negative two's complement", func(t *testing.T) {
		m := specs.MetricSpec{Name: "delta", Size: 2, Scale: 1, Signed: true, Type: "gauge"}
		got, err := EncodeValueToEDT(-100, m)
		if err != nil {
			t.Fatalf("EncodeValueToEDT() error = %v", err)
		}
		if len(got) != 2 || got[0] != 0xFF || got[1] != 0x9C {
			t.Fatalf("got %v, want [0xFF 0x9C]", got)
		}
		// Round-trips back through parseInteger.
		back, err := parseInteger(got, true)
		if err != nil {
			t.Fatalf("parseInteger() error = %v", err)
		}
		if back != -100 {
			t.Fatalf("round-trip = %d, want -100", back)
		}
	})
}

func TestFPRoundingAfterScale(t *testing.T) {
	cases := []struct {
		name  string
		raw   []byte
		scale float64
		want  float64
	}{
		{"638 * 0.1 = 63.8", []byte{0x00, 0x00, 0x02, 0x7E}, 0.1, 63.8},
		{"87 * 0.1 = 8.7", []byte{0x00, 0x00, 0x00, 0x57}, 0.1, 8.7},
		{"29 * 0.1 = 2.9", []byte{0x00, 0x00, 0x00, 0x1D}, 0.1, 2.9},
		{"51 * 0.1 = 5.1", []byte{0x00, 0x00, 0x00, 0x33}, 0.1, 5.1},
		{"7 * 0.1 = 0.7", []byte{0x00, 0x00, 0x00, 0x07}, 0.1, 0.7},
		{"59790 * 0.001 = 59.79", []byte{0x00, 0x00, 0xE9, 0x8E}, 0.001, 59.79},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := specs.MetricSpec{Name: "test", Size: 4, Scale: tc.scale, Type: "gauge"}
			got, ok, reason := parseEDTWithReason(tc.raw, m)
			if !ok {
				t.Fatalf("parseEDTWithReason not ok: %s", reason)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParsePropsToMetrics_MultiplierEPC(t *testing.T) {
	mulSpec := specs.MetricSpec{
		EPC:           0xC0,
		Name:          "cumulative_energy_normal_kwh",
		Size:          4,
		Scale:         1,
		Type:          "counter",
		MultiplierEPC: 0xC2,
		MultiplierMap: map[int]float64{0x00: 1, 0x02: 0.01},
	}

	t.Run("missing multiplier EPC skips metric", func(t *testing.T) {
		props := []Property{{EPC: 0xC0, PDC: 4, EDT: []byte{0x00, 0x00, 0x03, 0xE8}}}
		out := ParsePropsToMetrics(props, []specs.MetricSpec{mulSpec})
		if _, ok := out["cumulative_energy_normal_kwh"]; ok {
			t.Fatal("expected metric to be skipped when multiplier EPC is absent")
		}
	})

	t.Run("unknown multiplier value skips metric", func(t *testing.T) {
		props := []Property{
			{EPC: 0xC0, PDC: 4, EDT: []byte{0x00, 0x00, 0x03, 0xE8}},
			{EPC: 0xC2, PDC: 1, EDT: []byte{0x99}},
		}
		out := ParsePropsToMetrics(props, []specs.MetricSpec{mulSpec})
		if _, ok := out["cumulative_energy_normal_kwh"]; ok {
			t.Fatal("expected metric to be skipped when multiplier value is unknown")
		}
	})

	t.Run("valid multiplier applies scale", func(t *testing.T) {
		props := []Property{
			{EPC: 0xC0, PDC: 4, EDT: []byte{0x00, 0x00, 0x03, 0xE8}},
			{EPC: 0xC2, PDC: 1, EDT: []byte{0x02}},
		}
		out := ParsePropsToMetrics(props, []specs.MetricSpec{mulSpec})
		if got := out["cumulative_energy_normal_kwh"].Value; got != 10 {
			t.Fatalf("got %v, want 10", got)
		}
	})
}

func TestDecodeUID_IPFallbackWithNormalizedHost(t *testing.T) {
	tr := NewTransport(false)
	tr.SetNameResolver(func(ip string) string { return "living_ac" })
	client := NewClient(tr, 5)

	addr := "192.0.2.15:3610"
	// Even when hostLabel includes device name, normalizeHost(addr) yields raw IP for decodeUID fallback.
	if got := client.hostLabel(addr); got != "living_ac (192.0.2.15)" {
		t.Fatalf("hostLabel = %q", got)
	}
	uid := decodeUID([]byte{0xFE}, normalizeHost(addr))
	if uid != "002015" {
		t.Fatalf("decodeUID fallback = %q, want 002015", uid)
	}
}
