package echonet

import (
	"bytes"
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestNormalizeHost(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"192.168.0.10:3610", "192.168.0.10"},
		{"192.168.0.10", "192.168.0.10"},
		{"10.0.0.1:1234", "10.0.0.1"},
	}
	for _, tt := range tests {
		if got := normalizeHost(tt.in); got != tt.want {
			t.Errorf("normalizeHost(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWaiterKey(t *testing.T) {
	// Stable, collision-free across (host, tid).
	a := waiterKey("192.168.0.10", 0x0001)
	b := waiterKey("192.168.0.10", 0x0002)
	c := waiterKey("192.168.0.11", 0x0001)
	if a == b || a == c || b == c {
		t.Fatalf("waiterKey collisions: %q %q %q", a, b, c)
	}
	if got := waiterKey("192.168.0.10", 0x00ab); got != "192.168.0.10|00ab" {
		t.Fatalf("waiterKey = %q, want 192.168.0.10|00ab", got)
	}
}

func TestIsPortBindFailure(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"EADDRINUSE", syscall.EADDRINUSE, true},
		{"EACCES", syscall.EACCES, true},
		{"wrapped EADDRINUSE", errors.New("listen udp: address already in use"), true},
		{"permission denied text", errors.New("bind: permission denied"), true},
		{"unrelated error", errors.New("connection refused"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPortBindFailure(tt.err); got != tt.want {
				t.Fatalf("isPortBindFailure(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestNextTIDWraps(t *testing.T) {
	// NextTID is a uint16 truncation of an atomic uint32; just confirm it keeps
	// advancing and stays within uint16 across many calls.
	tr := NewTransport(false)
	prev := tr.NextTID()
	for i := 0; i < 5; i++ {
		cur := tr.NextTID()
		if cur != prev+1 {
			t.Fatalf("NextTID not sequential: %d then %d", prev, cur)
		}
		prev = cur
	}
}

func TestCallerContext(t *testing.T) {
	ctx := context.Background()
	if got := CallerFromContext(ctx); got != "" {
		t.Errorf("expected empty caller for default context, got %q", got)
	}

	tagged := ContextWithCaller(ctx, "epcube:scraper:10s")
	if got := CallerFromContext(tagged); got != "epcube:scraper:10s" {
		t.Errorf("expected caller 'epcube:scraper:10s', got %q", got)
	}
}

func TestInFlightCounter(t *testing.T) {
	tr := NewTransport(false)
	if got := tr.InFlight(); got != 0 {
		t.Fatalf("expected 0 in-flight ops initially, got %d", got)
	}
	tr.inFlight.Add(2)
	if got := tr.InFlight(); got != 2 {
		t.Fatalf("expected 2 in-flight ops, got %d", got)
	}
	tr.inFlight.Add(-2)
	if got := tr.InFlight(); got != 0 {
		t.Fatalf("expected 0 in-flight ops after decrement, got %d", got)
	}
}

func TestExpiredWaiters(t *testing.T) {
	tr := NewTransport(false)
	key := "192.0.2.249:0042"

	// Pop non-existent key
	if _, ok := tr.checkAndPopExpiredWaiter(key); ok {
		t.Fatal("expected ok=false for non-existent expired waiter")
	}

	// Record and pop
	tr.recordExpiredWaiter(key, "epcube:reconciler")
	exp, ok := tr.checkAndPopExpiredWaiter(key)
	if !ok {
		t.Fatal("expected ok=true for recorded expired waiter")
	}
	if exp.caller != "epcube:reconciler" {
		t.Errorf("expected caller 'epcube:reconciler', got %q", exp.caller)
	}
	if time.Since(exp.expiredAt) > 5*time.Second {
		t.Errorf("unexpected expiredAt timestamp %v", exp.expiredAt)
	}

	// Second pop should return false (already popped)
	if _, ok := tr.checkAndPopExpiredWaiter(key); ok {
		t.Fatal("expected ok=false after waiter was already popped")
	}
}

func TestFormatCallerInfo(t *testing.T) {
	tr := NewTransport(false)
	if got := tr.formatCallerInfo(""); got != " (in_flight=0)" {
		t.Fatalf("formatCallerInfo(\"\") = %q, want %q", got, " (in_flight=0)")
	}
	tr.inFlight.Add(3)
	if got := tr.formatCallerInfo("epcube:scraper"); got != ` (caller="epcube:scraper", in_flight=3)` {
		t.Fatalf("formatCallerInfo(\"epcube:scraper\") = %q", got)
	}
}

func TestDispatchFixedConnFrame(t *testing.T) {
	addr := &net.UDPAddr{IP: net.ParseIP("192.168.0.10"), Port: echonetPort}
	payload := []byte{0x10, 0x81, 0x12, 0x34, 0x01, 0x30, 0x01, 0x05, 0xFF, 0x01, 0x72, 0x00}

	t.Run("routes matching waiter", func(t *testing.T) {
		tr := NewTransport(false)
		waitCh := make(chan UDPFrame, 1)
		infCh := make(chan UDPFrame, 1)
		tr.SetNotificationChan(infCh)
		key := waiterKey("192.168.0.10", 0x1234)
		tr.addWaiter(key, waitCh)

		tr.dispatchFixedConnFrame(addr, payload)

		select {
		case got := <-waitCh:
			if !bytes.Equal(got.Data, payload) {
				t.Fatalf("waiter payload = % x, want % x", got.Data, payload)
			}
		default:
			t.Fatal("expected frame on waiter channel")
		}
		select {
		case got := <-infCh:
			t.Fatalf("did not expect frame on notification channel, got % x", got.Data)
		default:
		}
	})

	t.Run("routes unsolicited frame to notification channel", func(t *testing.T) {
		tr := NewTransport(false)
		infCh := make(chan UDPFrame, 1)
		tr.SetNotificationChan(infCh)
		tr.recordExpiredWaiter(waiterKey("192.168.0.10", 0x1234), "test:caller")

		tr.dispatchFixedConnFrame(addr, payload)

		select {
		case got := <-infCh:
			if !bytes.Equal(got.Data, payload) {
				t.Fatalf("notification payload = % x, want % x", got.Data, payload)
			}
		default:
			t.Fatal("expected frame on notification channel")
		}
		if _, ok := tr.checkAndPopExpiredWaiter(waiterKey("192.168.0.10", 0x1234)); ok {
			t.Fatal("expected expired waiter entry to be popped")
		}
	})
}

func TestResolveMulticastInterface(t *testing.T) {
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		t.Skip("no local network interfaces available")
	}
	sampleIface := ifaces[0].Name

	t.Run("accepts interface name with whitespace", func(t *testing.T) {
		iface, label, err := resolveMulticastInterface(" " + sampleIface + " ")
		if err != nil {
			t.Fatalf("resolveMulticastInterface(%q) error = %v", sampleIface, err)
		}
		if iface == nil || iface.Name != sampleIface || label != sampleIface {
			t.Fatalf("got iface=%v label=%q, want %q", iface, label, sampleIface)
		}
	})

	t.Run("accepts IPv4 address", func(t *testing.T) {
		_, label, err := resolveMulticastInterface(" 127.0.0.1 ")
		if err != nil {
			t.Fatalf("resolveMulticastInterface(127.0.0.1) error = %v", err)
		}
		if label == "" {
			t.Fatal("expected non-empty label for IPv4 address")
		}
	})

	t.Run("rejects unknown interface name", func(t *testing.T) {
		if _, _, err := resolveMulticastInterface("nonexistent_iface_99"); err == nil {
			t.Fatal("expected error for unknown interface name")
		}
	})

	t.Run("rejects empty entry", func(t *testing.T) {
		if _, _, err := resolveMulticastInterface("   "); err == nil {
			t.Fatal("expected error for empty entry")
		}
	})
}

func TestResolveInvalidMulticastAddress(t *testing.T) {
	for _, addr := range []string{"::1", "255.255.255.255"} {
		if _, _, err := resolveMulticastInterface(addr); err == nil {
			t.Errorf("accepted %s", addr)
		}
	}
}
