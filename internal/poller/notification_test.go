package poller

import (
	"testing"
	"time"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
	"github.com/inexcession/echonetgo/internal/specs"
)

func TestShouldSkipPoll_NoNotifyEPCs(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	// No STATMAP registered — should never skip.
	if c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return false when no STATMAP is registered")
	}
}

func TestShouldSkipPoll_NotInSTATMAP(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	// Register STATMAP with only 0x80.
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	c.RecordPush(dev, []byte{0x80})
	// 0xB3 is not in STATMAP — should not skip.
	if c.ShouldSkipPoll(dev, 0xB3, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return false for EPC not in STATMAP")
	}
}

func TestShouldSkipPoll_FreshPush(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	c.RecordPush(dev, []byte{0x80})
	// Just pushed — should skip within freshness window.
	if !c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return true for recently pushed EPC")
	}
}

func TestShouldSkipPoll_StalePush(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	// Manually inject an old push time.
	key := deviceKey(dev)
	c.mu.Lock()
	c.lastPush[key] = map[byte]time.Time{0x80: time.Now().Add(-5 * time.Minute)}
	c.mu.Unlock()
	// Push is stale — should not skip.
	if c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return false for stale push outside freshness window")
	}
}

func TestShouldSkipPoll_NoPushRecorded(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	// STATMAP registered but no push ever received — should not skip.
	if c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return false when no push has been recorded")
	}
}

func TestShouldSkipPoll_ForcePolling(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "test", IP: "192.0.2.1", Class: "home_ac"}
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	c.RecordPush(dev, []byte{0x80})
	c.SetForcePolling(true)
	// Force polling overrides — should never skip.
	if c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("ShouldSkipPoll should return false when force polling is enabled")
	}
}

func TestUpdateFromINF_MergesAndCallsCallback(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "ecocute", IP: "192.0.2.248", Class: "ecocute"}
	c.SetDeviceSpecs(dev, []specs.MetricSpec{
		{EPC: 0xC3, Name: "hot_water_supply_status", Size: 1, Scale: 1, Type: "gauge"},
		{EPC: 0x80, Name: "operation_status", Size: 1, Scale: 1, Type: "gauge"},
	})

	// Seed a polled metric.
	c.Update(dev, "1m", time.Minute, true, 0.1, map[string]echonet.MetricValue{
		"operation_status": {Value: 0x30, Type: "gauge"},
	}, "")

	var cbCalled int
	var cbMetrics map[string]echonet.MetricValue
	c.SetOnUpdate(func(st DeviceState) {
		cbCalled++
		cbMetrics = st.Metrics
		if !st.Success {
			t.Error("UpdateFromINF callback should report success=true")
		}
	})

	// Simulate INF push for hot_water_supply_status.
	c.UpdateFromINF(dev, map[string]echonet.MetricValue{
		"hot_water_supply_status": {Value: 0x41, Type: "gauge"},
	})

	if cbCalled != 1 {
		t.Fatalf("callback called %d times, want 1", cbCalled)
	}
	// Should contain both the polled metric and the pushed metric.
	if cbMetrics["operation_status"].Value != 0x30 {
		t.Fatalf("operation_status = %v, want 48", cbMetrics["operation_status"].Value)
	}
	if cbMetrics["hot_water_supply_status"].Value != 0x41 {
		t.Fatalf("hot_water_supply_status = %v, want 65", cbMetrics["hot_water_supply_status"].Value)
	}
}

func TestIngestNotification_E2E(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "ecocute", IP: "192.0.2.248", Class: "ecocute"}
	c.SetDeviceEOJ(dev, [3]byte{0x02, 0x6B, 0x01})
	c.SetNotificationEPCs(dev, map[byte]struct{}{0xC3: {}})
	c.SetDeviceSpecs(dev, []specs.MetricSpec{
		{EPC: 0xC3, Name: "hot_water_supply_status", Size: 1, Scale: 1, Type: "gauge"},
	})

	var called bool
	var state DeviceState
	c.SetOnUpdate(func(st DeviceState) {
		called = true
		state = st
	})

	props := []echonet.Property{
		{EPC: 0xC3, PDC: 1, EDT: []byte{0x41}},
	}
	devices := []config.Device{dev}
	c.IngestNotification("192.0.2.248", [3]byte{0x02, 0x6B, 0x01}, props, devices)

	if !called {
		t.Fatal("IngestNotification did not trigger update callback")
	}
	if state.Metrics["hot_water_supply_status"].Value != 0x41 {
		t.Fatalf("metric value = %v, want 0x41", state.Metrics["hot_water_supply_status"].Value)
	}
	// Check that push was recorded for STATMAP freshness
	if !c.ShouldSkipPoll(dev, 0xC3, time.Minute) {
		t.Fatal("expected 0xC3 to be skipped after notification push")
	}
}

func TestFindDeviceByIPAndEOJ(t *testing.T) {
	c := NewCache()
	dev1 := config.Device{Name: "ac_house", IP: "192.0.2.249", Class: "home_ac"}
	dev2 := config.Device{Name: "breaker", IP: "192.0.2.249", Class: "power_distribution_board_metering"}
	c.SetDeviceEOJ(dev1, [3]byte{0x01, 0x30, 0x01})
	c.SetDeviceEOJ(dev2, [3]byte{0x02, 0x87, 0x01})

	devices := []config.Device{dev1, dev2}

	// Match AC.
	found, ok := c.FindDeviceByIPAndEOJ("192.0.2.249", [3]byte{0x01, 0x30, 0x01}, devices)
	if !ok || found.Name != "ac_house" {
		t.Fatalf("expected ac_house, got %v ok=%v", found.Name, ok)
	}

	// Match breaker.
	found, ok = c.FindDeviceByIPAndEOJ("192.0.2.249", [3]byte{0x02, 0x87, 0x01}, devices)
	if !ok || found.Name != "breaker" {
		t.Fatalf("expected breaker, got %v ok=%v", found.Name, ok)
	}

	// No match — different IP.
	_, ok = c.FindDeviceByIPAndEOJ("192.0.2.250", [3]byte{0x01, 0x30, 0x01}, devices)
	if ok {
		t.Fatal("expected no match for wrong IP")
	}

	// No match — different EOJ class.
	_, ok = c.FindDeviceByIPAndEOJ("192.0.2.249", [3]byte{0x02, 0x6B, 0x01}, devices)
	if ok {
		t.Fatal("expected no match for unregistered EOJ class")
	}
}

func TestRecordPush_MultipleEPCs(t *testing.T) {
	c := NewCache()
	dev := config.Device{Name: "ac", IP: "192.0.2.1", Class: "home_ac"}
	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}, 0xB0: {}, 0xA0: {}})

	c.RecordPush(dev, []byte{0x80, 0xB0})

	// Both pushed EPCs should be skippable.
	if !c.ShouldSkipPoll(dev, 0x80, 2*time.Minute) {
		t.Fatal("0x80 should be skippable after push")
	}
	if !c.ShouldSkipPoll(dev, 0xB0, 2*time.Minute) {
		t.Fatal("0xB0 should be skippable after push")
	}
	// 0xA0 was not pushed — should not skip.
	if c.ShouldSkipPoll(dev, 0xA0, 2*time.Minute) {
		t.Fatal("0xA0 should NOT be skippable (not pushed)")
	}
}

func TestIngestNotification_MultiplierEPC(t *testing.T) {
	mulMap := map[int]float64{0x00: 1.0, 0x02: 0.01}
	dev := config.Device{Name: "breaker", IP: "192.0.2.20", Class: "power_dist_board"}
	devSpecs := []specs.MetricSpec{
		{
			EPC:           0xC0,
			Name:          "cumulative_energy_normal_kwh",
			Size:          4,
			Scale:         1,
			Type:          "counter",
			MultiplierEPC: 0xC2,
			MultiplierMap: mulMap,
		},
		{
			EPC:  0xC2,
			Name: "energy_unit",
			Size: 1,
			Type: "gauge",
		},
	}

	t.Run("skips unscaled value and does not record push when multiplier uncached", func(t *testing.T) {
		c := NewCache()
		c.SetDeviceEOJ(dev, [3]byte{0x02, 0x87, 0x01})
		c.SetNotificationEPCs(dev, map[byte]struct{}{0xC0: {}})
		c.SetDeviceSpecs(dev, devSpecs)

		c.IngestNotification(dev.IP, [3]byte{0x02, 0x87, 0x01}, []echonet.Property{
			{EPC: 0xC0, PDC: 4, EDT: []byte{0x00, 0x00, 0x03, 0xE8}}, // raw 1000
		}, []config.Device{dev})

		_, _, _, metrics := c.Get(dev)
		if _, ok := metrics["cumulative_energy_normal_kwh"]; ok {
			t.Fatal("expected cumulative_energy_normal_kwh to be skipped when multiplier is uncached")
		}
		if c.ShouldSkipPoll(dev, 0xC0, time.Minute) {
			t.Fatal("expected 0xC0 not to be marked pushed when metric was skipped")
		}
	})

	t.Run("applies cached multiplier EPC during INF ingest", func(t *testing.T) {
		c := NewCache()
		c.SetDeviceEOJ(dev, [3]byte{0x02, 0x87, 0x01})
		c.SetNotificationEPCs(dev, map[byte]struct{}{0xC0: {}})
		c.SetDeviceSpecs(dev, devSpecs)
		c.Update(dev, "24h", 24*time.Hour, true, 0.1, map[string]echonet.MetricValue{
			"energy_unit": {Value: 0x02, Type: "gauge"}, // 0.01 multiplier
		}, "")

		c.IngestNotification(dev.IP, [3]byte{0x02, 0x87, 0x01}, []echonet.Property{
			{EPC: 0xC0, PDC: 4, EDT: []byte{0x00, 0x00, 0x03, 0xE8}}, // raw 1000 * 0.01 = 10
		}, []config.Device{dev})

		_, _, _, metrics := c.Get(dev)
		mv, ok := metrics["cumulative_energy_normal_kwh"]
		if !ok {
			t.Fatal("expected cumulative_energy_normal_kwh to be ingested with cached multiplier")
		}
		if mv.Value != 10 {
			t.Fatalf("value = %v, want 10", mv.Value)
		}
		if !c.ShouldSkipPoll(dev, 0xC0, time.Minute) {
			t.Fatal("expected 0xC0 to be marked pushed after successful multiplier ingest")
		}
	})
}

func TestPollRequestIncludesFreshMultiplier(t *testing.T) {
	s := Scheduler{cache: NewCache()}
	dev := config.Device{Name: "meter"}
	s.cache.SetNotificationEPCs(dev, map[byte]struct{}{0xC0: {}})
	s.cache.RecordPush(dev, []byte{0xC0})
	for _, metrics := range [][]specs.MetricSpec{
		{{EPC: 0xC0}, {EPC: 0xE0, MultiplierEPC: 0xC0}},
		{{EPC: 0xE0, MultiplierEPC: 0xC0}, {EPC: 0xC0}},
	} {
		epcs, polled, _ := s.pollRequest(dev, metrics, time.Minute)
		if len(epcs) != 2 || epcs[0] != 0xE0 || epcs[1] != 0xC0 || len(polled) != 1 || polled[0].EPC != 0xE0 {
			t.Fatalf("request %x, metrics %+v", epcs, polled)
		}
	}
}
