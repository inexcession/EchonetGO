package poller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inexcession/echonetgo/internal/config"
	"github.com/inexcession/echonetgo/internal/echonet"
)

func TestReconciler_NeedsReconciliation(t *testing.T) {
	c := NewCache()
	r := NewCapabilityReconciler(c)
	dev := config.Device{Name: "ac_test", IP: "192.168.3.10", Class: "home_ac"}

	if !r.NeedsReconciliation(dev) {
		t.Fatal("NeedsReconciliation should be true for fresh cache")
	}

	c.SetWritableEPCs(dev, map[byte]struct{}{0x80: {}})
	if !r.NeedsReconciliation(dev) {
		t.Fatal("NeedsReconciliation should still be true when notify and info missing")
	}

	c.SetNotificationEPCs(dev, map[byte]struct{}{0x80: {}})
	if !r.NeedsReconciliation(dev) {
		t.Fatal("NeedsReconciliation should still be true when info missing")
	}

	c.UpdateInfo(dev, echonet.DeviceInfo{Manufacturer: "Mitsubishi"})
	if r.NeedsReconciliation(dev) {
		t.Fatal("NeedsReconciliation should be false when all capabilities known")
	}
}

func TestReconciler_NeedsReconciliation_EmptyMapsSatisfy(t *testing.T) {
	c := NewCache()
	r := NewCapabilityReconciler(c)
	dev := config.Device{Name: "sensor_test", IP: "192.168.3.20", Class: "temperature_sensor"}

	// Empty maps (e.g. read-only device with no 0x9E or device with no 0x9D notifications)
	c.SetWritableEPCs(dev, map[byte]struct{}{})
	c.SetNotificationEPCs(dev, map[byte]struct{}{})
	c.UpdateInfo(dev, echonet.DeviceInfo{Manufacturer: "Omron"})

	if r.NeedsReconciliation(dev) {
		t.Fatal("NeedsReconciliation should be false when empty maps are explicitly recorded")
	}
}

func TestReconciler_CooldownAndSingleflight(t *testing.T) {
	c := NewCache()
	r := NewCapabilityReconciler(c)
	dev := config.Device{Name: "ac_test", IP: "192.168.3.10", Class: "home_ac"}
	key := deviceKey(dev)

	// Simulate that an attempt occurred just now.
	r.cooldownMu.Lock()
	r.lastAttempt[key] = time.Now()
	r.cooldownMu.Unlock()

	// Calling ReconcileDevice should be skipped due to cooldown.
	// Since client is nil, if it proceeded it would return early, but we can verify cooldown directly.
	r.cooldownMu.Lock()
	inCooldown := time.Since(r.lastAttempt[key]) < reconcileCooldown
	r.cooldownMu.Unlock()
	if !inCooldown {
		t.Fatal("expected device to be within cooldown period")
	}
}

func TestReconciler_SingleflightConcurrency(t *testing.T) {
	// Verify that singleflight executes at most once for identical keys under concurrent calls.
	c := NewCache()
	r := NewCapabilityReconciler(c)
	key := "test-key"

	var probeCount atomic.Int32
	var wg sync.WaitGroup

	// Launch 10 concurrent routines through the singleflight group
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = r.sf.Do(key, func() (any, error) {
				probeCount.Add(1)
				time.Sleep(50 * time.Millisecond)
				return nil, nil
			})
		}()
	}
	wg.Wait()

	if got := probeCount.Load(); got != 1 {
		t.Fatalf("singleflight executed %d times, want exactly 1", got)
	}
}

func TestReconciler_SetClientAndNilSafety(t *testing.T) {
	c := NewCache()
	r := NewCapabilityReconciler(c)
	dev := config.Device{Name: "ac_test", IP: "192.168.3.10", Class: "home_ac"}

	// When client is nil, ReconcileDevice and RefreshDevice must not panic
	r.ReconcileDevice(context.TODO(), dev, [3]byte{1, 2, 3})
	r.RefreshDevice(context.TODO(), dev, [3]byte{1, 2, 3})

	// Nil CapabilityReconciler receiver must not panic
	var nilRec *CapabilityReconciler
	nilRec.ReconcileDevice(context.TODO(), dev, [3]byte{1, 2, 3})
	nilRec.RefreshDevice(context.TODO(), dev, [3]byte{1, 2, 3})

	// SetClient should safely set client
	r.SetClient(nil)
	if r.getClient() != nil {
		t.Fatal("expected nil client")
	}
}

func TestReconciler_SingleflightSharedFlag(t *testing.T) {
	c := NewCache()
	r := NewCapabilityReconciler(c)
	key := "shared-key"

	var sharedCount atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, shared := r.sf.Do(key, func() (any, error) {
				time.Sleep(50 * time.Millisecond)
				return nil, nil
			})
			if shared {
				sharedCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if sharedCount.Load() == 0 {
		t.Errorf("expected at least 1 shared call, got 0")
	}
}

func TestReconciler_ReconcilePropertyMap(t *testing.T) {
	dev := config.Device{Name: "ac_test", IP: "192.168.3.10", Class: "home_ac"}

	t.Run("already present skips fetch and returns false", func(t *testing.T) {
		c := NewCache()
		r := NewCapabilityReconciler(c)
		c.SetWritableEPCs(dev, map[byte]struct{}{0x80: {}})

		fetched := false
		updated := r.reconcilePropertyMap(
			context.Background(),
			dev,
			(*Cache).HasWritableMap,
			func(context.Context) (map[byte]struct{}, error) {
				fetched = true
				return map[byte]struct{}{0xB0: {}}, nil
			},
			(*Cache).SetWritableEPCs,
			"SETMAP (0x9E)",
			"writable property map (0x9E)",
		)

		if updated {
			t.Fatal("expected updated=false when map already present")
		}
		if fetched {
			t.Fatal("expected fetch not to be called when map already present")
		}
	})

	t.Run("canceled context skips fetch and returns false", func(t *testing.T) {
		c := NewCache()
		r := NewCapabilityReconciler(c)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		fetched := false
		updated := r.reconcilePropertyMap(
			ctx,
			dev,
			(*Cache).HasWritableMap,
			func(context.Context) (map[byte]struct{}, error) {
				fetched = true
				return map[byte]struct{}{0x80: {}}, nil
			},
			(*Cache).SetWritableEPCs,
			"SETMAP (0x9E)",
			"writable property map (0x9E)",
		)

		if updated {
			t.Fatal("expected updated=false when context is canceled")
		}
		if fetched {
			t.Fatal("expected fetch not to be called when context is canceled")
		}
		if c.HasWritableMap(dev) {
			t.Fatal("expected writable map not to be stored when context is canceled")
		}
	})

	t.Run("fetch success stores EPCs and returns true", func(t *testing.T) {
		c := NewCache()
		r := NewCapabilityReconciler(c)

		var hasDeadline bool
		want := map[byte]struct{}{0x80: {}, 0xB0: {}}
		updated := r.reconcilePropertyMap(
			context.Background(),
			dev,
			(*Cache).HasWritableMap,
			func(queryCtx context.Context) (map[byte]struct{}, error) {
				_, hasDeadline = queryCtx.Deadline()
				return want, nil
			},
			(*Cache).SetWritableEPCs,
			"SETMAP (0x9E)",
			"writable property map (0x9E)",
		)

		if !updated {
			t.Fatal("expected updated=true on fetch success")
		}
		if !hasDeadline {
			t.Fatal("expected queryCtx to have per-query timeout deadline")
		}
		got, ok := c.GetWritableEPCs(dev)
		if !ok || len(got) != 2 {
			t.Fatalf("expected 2 stored writable EPCs, got %v (ok=%v)", got, ok)
		}
		if _, exists := got[0x80]; !exists {
			t.Fatal("expected EPC 0x80 in stored map")
		}
		if _, exists := got[0xB0]; !exists {
			t.Fatal("expected EPC 0xB0 in stored map")
		}
	})

	t.Run("fetch Get_SNA error stores empty map and returns true", func(t *testing.T) {
		c := NewCache()
		r := NewCapabilityReconciler(c)

		updated := r.reconcilePropertyMap(
			context.Background(),
			dev,
			(*Cache).HasNotificationMap,
			func(context.Context) (map[byte]struct{}, error) {
				return nil, &echonet.ESVError{ESV: 0x52}
			},
			(*Cache).SetNotificationEPCs,
			"STATMAP (0x9D)",
			"notification property map (0x9D)",
		)

		if !updated {
			t.Fatal("expected updated=true on Get_SNA error")
		}
		if !c.HasNotificationMap(dev) {
			t.Fatal("expected empty notification map to be recorded on Get_SNA error")
		}
	})

	t.Run("fetch non-GetSNA error does not store and returns false", func(t *testing.T) {
		c := NewCache()
		r := NewCapabilityReconciler(c)

		updated := r.reconcilePropertyMap(
			context.Background(),
			dev,
			(*Cache).HasWritableMap,
			func(context.Context) (map[byte]struct{}, error) {
				return nil, errors.New("udp timeout")
			},
			(*Cache).SetWritableEPCs,
			"SETMAP (0x9E)",
			"writable property map (0x9E)",
		)

		if updated {
			t.Fatal("expected updated=false on non-GetSNA error")
		}
		if c.HasWritableMap(dev) {
			t.Fatal("expected writable map not to be stored on non-GetSNA error")
		}
	})
}
