package echonet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"
)

const maxSendAttempts = 2

// Transport manages the shared UDP connection for ECHONET Lite communication.
// It owns the port-3610 socket, per-host serialization locks, and the TID
// counter. Create one Transport and share it across all Client instances.
type Transport struct {
	tidCounter     atomic.Uint32
	inFlight       atomic.Int32
	hostLockMu     sync.Mutex
	hostLocks      map[string]*sync.Mutex
	fixedConnMu    sync.Mutex
	fixedConn      *net.UDPConn
	waitersMu      sync.Mutex
	waiters        map[string]chan UDPFrame
	expiredWaiters map[string]expiredWaiter
	strictSource   bool
	infChan        chan UDPFrame
	nameResolver   func(ip string) string // optional: IP -> device name
}

type expiredWaiter struct {
	expiredAt time.Time
	caller    string
}

// InFlight returns the number of currently active Send / SendFireAndForget operations.
func (t *Transport) InFlight() int32 {
	return t.inFlight.Load()
}

// UDPFrame holds a raw UDP datagram and its source address.
type UDPFrame struct {
	From *net.UDPAddr
	Data []byte
}

// NewTransport creates a Transport. If strictSourcePort3610 is true, all requests
// must originate from local UDP port 3610 with no fallback to an ephemeral port.
func NewTransport(strictSourcePort3610 bool) *Transport {
	return &Transport{
		hostLocks:      make(map[string]*sync.Mutex),
		waiters:        make(map[string]chan UDPFrame),
		expiredWaiters: make(map[string]expiredWaiter),
		strictSource:   strictSourcePort3610,
	}
}

// SetNotificationChan sets the channel that receives unsolicited frames
// (INF/INFC notifications) that have no matching request waiter.
func (t *Transport) SetNotificationChan(ch chan UDPFrame) {
	t.infChan = ch
}

// SetNameResolver registers an optional IP -> device-name lookup so log messages
// can show the device name alongside the IP.
func (t *Transport) SetNameResolver(fn func(ip string) string) {
	t.nameResolver = fn
}

// hostLabel returns "name (ip)" if a name resolver is set and knows the IP,
// otherwise just the IP.
func (t *Transport) hostLabel(ip string) string {
	if t.nameResolver != nil {
		if name := t.nameResolver(ip); name != "" {
			return name + " (" + ip + ")"
		}
	}
	return ip
}

// HostLabel returns "name (ip)" if a name resolver is set and knows the IP,
// otherwise just the IP.
func (t *Transport) HostLabel(ip string) string {
	return t.hostLabel(ip)
}

func (t *Transport) NotificationChan() chan UDPFrame {
	return t.infChan
}

type callerContextKey struct{}

// ContextWithCaller attaches a caller subsystem tag to ctx (e.g. "epcube:scraper:10s", "ac_house:reconciler").
func ContextWithCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerFromContext retrieves the caller subsystem tag from ctx, or returns "" if unset.
func CallerFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(callerContextKey{}).(string); ok {
		return v
	}
	return ""
}

// JoinMulticast joins the ECHONET Lite multicast group (224.0.23.0) on
// the shared port-3610 socket. Entries may be IPv4 addresses or interface names
// (e.g. "eth0", "end0.10"). If entries is empty, all suitable interfaces
// are auto-detected. Returns the list of entries/IPs that were successfully joined.
func (t *Transport) JoinMulticast(entries []string) []string {
	conn, err := t.getOrCreateFixedConn()
	if err != nil {
		clientLog.Warnf("multicast: cannot get shared socket: %v", err)
		return nil
	}
	mcastIP := net.ParseIP(MulticastAddr)
	if len(entries) > 0 {
		return t.joinMulticastOnEntries(conn, mcastIP, entries)
	}
	return t.joinMulticastAutoDetect(conn, mcastIP)
}

func (t *Transport) joinMulticastOnEntries(conn *net.UDPConn, mcastIP net.IP, entries []string) []string {
	var joined []string
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		iface, ifName, err := resolveMulticastInterface(entry)
		if err != nil {
			clientLog.Warnf("multicast: invalid interface %q, skipping: %v", entry, err)
			continue
		}
		if err := joinGroup(conn, iface, mcastIP); err != nil {
			clientLog.Warnf("multicast: failed to join %s on %s: %v", MulticastAddr, ifName, err)
			continue
		}
		clientLog.Infof("multicast: joined %s on %s", MulticastAddr, ifName)
		joined = append(joined, entry)
	}
	return joined
}

func resolveMulticastInterface(raw string) (*net.Interface, string, error) {
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return nil, "", fmt.Errorf("empty interface entry")
	}
	if ip := net.ParseIP(entry); ip != nil {
		if ip.To4() == nil {
			return nil, "", fmt.Errorf("expected an IPv4 interface address: %s", entry)
		}
		iface := findInterfaceByIP(ip)
		if iface == nil {
			return nil, "", fmt.Errorf("no interface with address %s", entry)
		}
		return iface, iface.Name + " (" + entry + ")", nil
	}
	iface, err := net.InterfaceByName(entry)
	if err != nil {
		return nil, "", err
	}
	return iface, iface.Name, nil
}

func (t *Transport) joinMulticastAutoDetect(conn *net.UDPConn, mcastIP net.IP) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		clientLog.Warnf("multicast: cannot enumerate interfaces: %v", err)
		return nil
	}
	var joined []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP.To4() == nil {
				continue
			}
			ifCopy := iface
			if err := joinGroup(conn, &ifCopy, mcastIP); err != nil {
				clientLog.Warnf("multicast: failed to join %s on %s (%s): %v",
					MulticastAddr, iface.Name, ipNet.IP, err)
				continue
			}
			clientLog.Infof("multicast: joined %s on %s (%s)", MulticastAddr, iface.Name, ipNet.IP)
			joined = append(joined, ipNet.IP.String())
		}
	}
	return joined
}

func joinGroup(conn *net.UDPConn, iface *net.Interface, group net.IP) error {
	// x/net/ipv4 performs IP_ADD_MEMBERSHIP using the interface-index (ip_mreqn)
	// form, which is more robust on multi-homed interfaces than hand-rolling
	// ip_mreq with the interface IP. A nil iface lets the kernel choose, matching
	// the previous behaviour. Wrapping the shared socket here does not interfere
	// with the reader goroutine; JoinGroup is a setsockopt, not a read.
	return ipv4.NewPacketConn(conn).JoinGroup(iface, &net.UDPAddr{IP: group})
}

func findInterfaceByIP(ip net.IP) *net.Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
				return &iface
			}
		}
	}
	return nil
}

// FixedConn returns the shared port-3610 connection for sending responses.
// Used by the notification handler to send INFC_Res.
func (t *Transport) FixedConn() *net.UDPConn {
	t.fixedConnMu.Lock()
	defer t.fixedConnMu.Unlock()
	return t.fixedConn
}

// Close releases the shared UDP connection.
func (t *Transport) Close() error {
	t.fixedConnMu.Lock()
	defer t.fixedConnMu.Unlock()
	if t.fixedConn != nil {
		err := t.fixedConn.Close()
		t.fixedConn = nil
		return err
	}
	return nil
}

// NextTID returns a monotonically increasing transaction ID.
func (t *Transport) NextTID() uint16 {
	return uint16(t.tidCounter.Add(1))
}

// Send sends a raw ECHONET frame to addr and returns the raw response.
// Host-level serialization, connection pooling, retry on timeout, and
// ephemeral-port fallback are handled transparently.
func (t *Transport) Send(ctx context.Context, addr string, req []byte, tid uint16, timeout time.Duration) ([]byte, error) {
	t.inFlight.Add(1)
	defer t.inFlight.Add(-1)

	caller := CallerFromContext(ctx)
	hostKey := normalizeHost(addr)
	hostLock := t.lockForHost(hostKey)

	lockStart := time.Now()
	hostLock.Lock()
	lockWait := time.Since(lockStart)
	defer hostLock.Unlock()

	if lockWait > 100*time.Millisecond {
		clientLog.Debugf("host lock contention on %s: waited %v to acquire lock%s",
			t.hostLabel(hostKey), lockWait.Round(time.Millisecond), t.formatCallerInfo(caller))
	}

	host := addr
	if _, _, err := net.SplitHostPort(addr); err != nil {
		host = net.JoinHostPort(addr, fmt.Sprint(echonetPort))
	}
	resp, err := t.sendWithRetry(ctx, host, req, tid, hostKey, echonetPort, timeout)
	if err == nil {
		return resp, nil
	}
	if t.strictSource {
		return nil, fmt.Errorf("failed to send from required local UDP port %d to %s: %w",
			echonetPort, hostKey, err)
	}
	if !isPortBindFailure(err) {
		return nil, err
	}
	clientLog.Warnf("failed to bind local UDP port %d for %s; falling back to ephemeral source port: %v",
		echonetPort, t.hostLabel(hostKey), err)
	resp, fallbackErr := t.sendFromPort(ctx, host, req, tid, hostKey, 0, timeout)
	if fallbackErr != nil {
		return nil, fmt.Errorf("failed local UDP port %d (%w), ephemeral fallback also failed: %w",
			echonetPort, err, fallbackErr)
	}
	return resp, nil
}

// SendFireAndForget sends a raw ECHONET frame without waiting for a response.
// Used for SetI (ESV 0x60) where the device is not expected to reply.
// Per-host serialization is still enforced to avoid interleaving with other requests.
func (t *Transport) SendFireAndForget(ctx context.Context, addr string, req []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t.inFlight.Add(1)
	defer t.inFlight.Add(-1)

	caller := CallerFromContext(ctx)
	hostKey := normalizeHost(addr)
	hostLock := t.lockForHost(hostKey)

	lockStart := time.Now()
	hostLock.Lock()
	lockWait := time.Since(lockStart)
	defer hostLock.Unlock()

	if lockWait > 100*time.Millisecond {
		clientLog.Debugf("host lock contention on %s: waited %v to acquire lock%s",
			t.hostLabel(hostKey), lockWait.Round(time.Millisecond), t.formatCallerInfo(caller))
	}

	host := addr
	if _, _, err := net.SplitHostPort(addr); err != nil {
		host = net.JoinHostPort(addr, fmt.Sprint(echonetPort))
	}
	remoteAddr, err := net.ResolveUDPAddr("udp4", host)
	if err != nil {
		return err
	}
	conn, err := t.getOrCreateFixedConn()
	if err != nil {
		return err
	}
	_, err = conn.WriteToUDP(req, remoteAddr)
	return err
}

func (t *Transport) sendWithRetry(ctx context.Context, host string, req []byte, tid uint16, hostKey string, localPort int, timeout time.Duration) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := t.sendFromPort(ctx, host, req, tid, hostKey, localPort, timeout)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !isTimeoutError(err) || attempt == maxSendAttempts {
			return nil, err
		}
		clientLog.Warnf("timeout waiting for response from %s via local UDP port %d (attempt %d/%d)%s, retrying",
			t.hostLabel(hostKey), localPort, attempt, maxSendAttempts, t.formatCallerInfo(CallerFromContext(ctx)))
	}
	return nil, lastErr
}

func (t *Transport) formatCallerInfo(caller string) string {
	if caller != "" {
		return fmt.Sprintf(" (caller=%q, in_flight=%d)", caller, t.InFlight())
	}
	return fmt.Sprintf(" (in_flight=%d)", t.InFlight())
}

func (t *Transport) sendFromPort(ctx context.Context, host string, req []byte, tid uint16, hostKey string, localPort int, timeout time.Duration) ([]byte, error) {
	remoteAddr, err := net.ResolveUDPAddr("udp4", host)
	if err != nil {
		return nil, err
	}
	if localPort == echonetPort {
		return t.sendViaSharedFixedPort(ctx, remoteAddr, req, tid, hostKey, timeout)
	}
	conn, err := openUDPConn(localPort)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return writeAndRead(ctx, conn, remoteAddr, req, tid, hostKey, timeout)
}

func (t *Transport) sendViaSharedFixedPort(ctx context.Context, remoteAddr *net.UDPAddr, req []byte, tid uint16, hostKey string, timeout time.Duration) ([]byte, error) {
	conn, err := t.getOrCreateFixedConn()
	if err != nil {
		return nil, err
	}
	key := waiterKey(remoteAddr.IP.String(), tid)
	respCh := make(chan UDPFrame, 1)
	t.addWaiter(key, respCh)
	defer t.removeWaiter(key)

	_, writeErr := conn.WriteToUDP(req, remoteAddr)
	if writeErr != nil {
		if !errors.Is(writeErr, net.ErrClosed) {
			return nil, writeErr
		}
		t.resetFixedConn(conn)
		conn, err = t.getOrCreateFixedConn()
		if err != nil {
			return nil, err
		}
		if _, writeErr = conn.WriteToUDP(req, remoteAddr); writeErr != nil {
			return nil, writeErr
		}
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case frame := <-respCh:
		if frame.From != nil && frame.From.Port != echonetPort {
			clientLog.Debugf("accepted response from %s with non-standard source UDP port %d", t.hostLabel(hostKey), frame.From.Port)
		}
		return frame.Data, nil
	case <-timer.C:
		t.recordExpiredWaiter(key, CallerFromContext(ctx))
		return nil, fmt.Errorf("read udp %s->%s:%d: i/o timeout", conn.LocalAddr().String(), remoteAddr.IP.String(), remoteAddr.Port)
	case <-ctx.Done():
		t.recordExpiredWaiter(key, CallerFromContext(ctx))
		return nil, ctx.Err()
	}
}

func (t *Transport) getOrCreateFixedConn() (*net.UDPConn, error) {
	t.fixedConnMu.Lock()
	defer t.fixedConnMu.Unlock()
	if t.fixedConn != nil {
		return t.fixedConn, nil
	}
	conn, err := openUDPConn(echonetPort)
	if err != nil {
		return nil, err
	}
	t.fixedConn = conn
	go t.startFixedConnReceiver(conn)
	return conn, nil
}

func (t *Transport) startFixedConnReceiver(conn *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				t.clearFixedConn(conn)
				return
			}
			clientLog.Warnf("fixed source-port UDP receiver error: %v", err)
			continue
		}
		if addr == nil || addr.IP == nil {
			continue
		}
		if n < minResponseLen {
			clientLog.Warnf("short UDP frame from %s:%d: got=%d expected>=%d", addr.IP.String(), addr.Port, n, minResponseLen)
			continue
		}
		t.dispatchFixedConnFrame(addr, buf[:n])
	}
}

func (t *Transport) clearFixedConn(conn *net.UDPConn) {
	t.fixedConnMu.Lock()
	if t.fixedConn == conn {
		t.fixedConn = nil
	}
	t.fixedConnMu.Unlock()
}

func (t *Transport) dispatchFixedConnFrame(addr *net.UDPAddr, data []byte) {
	tid := binary.BigEndian.Uint16(data[2:4])
	key := waiterKey(addr.IP.String(), tid)
	t.waitersMu.Lock()
	ch := t.waiters[key]
	t.waitersMu.Unlock()
	if ch == nil {
		t.handleUnsolicitedFrame(key, addr, tid, data)
		return
	}
	frame := UDPFrame{
		From: addr,
		Data: append([]byte(nil), data...),
	}
	select {
	case ch <- frame:
	default:
	}
}

func (t *Transport) handleUnsolicitedFrame(key string, addr *net.UDPAddr, tid uint16, data []byte) {
	if exp, ok := t.checkAndPopExpiredWaiter(key); ok {
		callerStr := ""
		if exp.caller != "" {
			callerStr = fmt.Sprintf(" (caller=%q)", exp.caller)
		}
		clientLog.Debugf("late response from %s: tid=0x%04x arrived %v after timeout%s",
			t.hostLabel(addr.IP.String()), tid, time.Since(exp.expiredAt).Round(time.Millisecond), callerStr)
	}
	if t.infChan == nil {
		clientLog.Debugf("ignoring unsolicited UDP frame from %s:%d: tid=0x%04x", addr.IP.String(), addr.Port, tid)
		return
	}
	if cap(t.infChan) > 0 && len(t.infChan) >= cap(t.infChan)*80/100 {
		clientLog.Warnf("notification channel near capacity: %d/%d frames", len(t.infChan), cap(t.infChan))
	}
	frame := UDPFrame{
		From: addr,
		Data: append([]byte(nil), data...),
	}
	select {
	case t.infChan <- frame:
	default:
		clientLog.Warnf("notification channel full, dropping frame from %s:%d tid=0x%04x", addr.IP.String(), addr.Port, tid)
	}
}

func (t *Transport) resetFixedConn(old *net.UDPConn) {
	t.fixedConnMu.Lock()
	defer t.fixedConnMu.Unlock()
	if t.fixedConn == old {
		_ = old.Close()
		t.fixedConn = nil
	}
}

func (t *Transport) lockForHost(host string) *sync.Mutex {
	t.hostLockMu.Lock()
	defer t.hostLockMu.Unlock()
	if m, ok := t.hostLocks[host]; ok {
		return m
	}
	m := &sync.Mutex{}
	t.hostLocks[host] = m
	return m
}

func (t *Transport) addWaiter(key string, ch chan UDPFrame) {
	t.waitersMu.Lock()
	t.waiters[key] = ch
	t.waitersMu.Unlock()
}

func (t *Transport) removeWaiter(key string) {
	t.waitersMu.Lock()
	delete(t.waiters, key)
	t.waitersMu.Unlock()
}

const maxExpiredWaiters = 128
const expiredWaitersTTL = 30 * time.Second

func (t *Transport) recordExpiredWaiter(key, caller string) {
	t.waitersMu.Lock()
	defer t.waitersMu.Unlock()

	now := time.Now()
	if len(t.expiredWaiters) >= maxExpiredWaiters {
		for k, v := range t.expiredWaiters {
			if now.Sub(v.expiredAt) > expiredWaitersTTL {
				delete(t.expiredWaiters, k)
			}
		}
		if len(t.expiredWaiters) >= maxExpiredWaiters {
			t.expiredWaiters = make(map[string]expiredWaiter)
		}
	}
	t.expiredWaiters[key] = expiredWaiter{
		expiredAt: now,
		caller:    caller,
	}
}

func (t *Transport) checkAndPopExpiredWaiter(key string) (expiredWaiter, bool) {
	t.waitersMu.Lock()
	defer t.waitersMu.Unlock()
	entry, ok := t.expiredWaiters[key]
	if ok {
		delete(t.expiredWaiters, key)
	}
	return entry, ok
}

func writeAndRead(ctx context.Context, conn *net.UDPConn, remoteAddr *net.UDPAddr, req []byte, tid uint16, hostKey string, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if _, err := conn.WriteToUDP(req, remoteAddr); err != nil {
		return nil, err
	}
	buf := make([]byte, 1024)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return nil, err
		}
		if addr.IP == nil || remoteAddr.IP == nil || !addr.IP.Equal(remoteAddr.IP) {
			clientLog.Debugf("ignoring frame from unexpected IP while waiting for %s: %v", hostKey, addr.IP)
			continue
		}
		if n < minResponseLen {
			clientLog.Warnf("short UDP frame from %s:%d: got=%d expected>=%d", hostKey, addr.Port, n, minResponseLen)
			continue
		}
		respTID := binary.BigEndian.Uint16(buf[2:4])
		if respTID == tid {
			if addr.Port != echonetPort {
				clientLog.Debugf("accepted response from %s with non-standard source UDP port %d", hostKey, addr.Port)
			}
			return append([]byte(nil), buf[:n]...), nil
		}
		clientLog.Debugf("ignoring stale UDP frame from %s:%d: expected tid=0x%04x got=0x%04x", hostKey, addr.Port, tid, respTID)
	}
}

func openUDPConn(localPort int) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, rawConn syscall.RawConn) error {
			var sockErr error
			if err := rawConn.Control(func(fd uintptr) {
				sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			}); err != nil {
				return err
			}
			return sockErr
		},
	}
	packetConn, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("0.0.0.0", fmt.Sprint(localPort)))
	if err != nil {
		return nil, err
	}
	udpConn, ok := packetConn.(*net.UDPConn)
	if !ok {
		_ = packetConn.Close()
		return nil, fmt.Errorf("not a UDP connection")
	}
	return udpConn, nil
}

func waiterKey(host string, tid uint16) string {
	return host + "|" + fmt.Sprintf("%04x", tid)
}

func normalizeHost(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		return host
	}
	return addr
}

func isPortBindFailure(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EACCES) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "address already in use") || strings.Contains(msg, "permission denied")
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "i/o timeout")
}
