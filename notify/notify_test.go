package notify

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// FR-SYSD-15
func TestClientSendsExactSystemdDatagrams(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	datagram := &fakeDatagram{}
	dialer := &fakeDialer{datagram: datagram}
	clock := newFakeClock()
	clock.monotonic = 4_711_123
	client, err := NewWithMonotonicClock(dialer, environment, clock)
	if err != nil {
		t.Fatal(err)
	}

	operations := []struct {
		name string
		call func() error
	}{
		{name: "ready", call: client.Ready},
		{name: "status", call: func() error { return client.Status("accepting requests") }},
		{name: "main pid", call: func() error { return client.MainPID(4711) }},
		{name: "watchdog", call: client.Watchdog},
		{name: "reloading", call: client.Reloading},
		{name: "stopping", call: client.Stopping},
	}
	for _, operation := range operations {
		if err := operation.call(); err != nil {
			t.Fatalf("%s: %v", operation.name, err)
		}
	}

	want := [][]byte{
		[]byte("READY=1"),
		[]byte("STATUS=accepting requests"),
		[]byte("MAINPID=4711"),
		[]byte("WATCHDOG=1"),
		[]byte("RELOADING=1\nMONOTONIC_USEC=4711123"),
		[]byte("STOPPING=1"),
	}
	if got := datagram.messages(); !reflect.DeepEqual(got, want) {
		t.Fatalf("datagrams = %q, want %q", got, want)
	}
	if got := dialer.addresses(); !reflect.DeepEqual(got, []string{"/run/notify.sock"}) {
		t.Fatalf("dialed addresses = %q", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, []string{"NOTIFY_SOCKET"}) {
		t.Fatalf("unset keys = %q", got)
	}
	if !client.Enabled() {
		t.Fatal("Enabled() = false, want true")
	}
	if got := clock.monotonicReadCount(); got != 1 {
		t.Fatalf("monotonic clock reads = %d, want 1", got)
	}
}

// FR-SYSD-15
func TestReloadingClockFailureDoesNotSendADatagram(t *testing.T) {
	t.Parallel()

	want := errors.New("clock failed")
	clock := newFakeClock()
	clock.monotonicErr = want
	datagram := &fakeDatagram{}
	client, err := NewWithMonotonicClock(
		&fakeDialer{datagram: datagram},
		newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"}),
		clock,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Reloading(); !errors.Is(err, want) {
		t.Fatalf("Reloading() = %v, want %v", err, want)
	}
	if got := datagram.messages(); len(got) != 0 {
		t.Fatalf("datagrams = %q, want none", got)
	}
	if got := clock.monotonicReadCount(); got != 1 {
		t.Fatalf("monotonic clock reads = %d, want 1", got)
	}
}

// FR-SYSD-14, NFR-SYSD-05
func TestClientNormalizesAbstractSocketAddress(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "@service-notify"})
	dialer := &fakeDialer{datagram: &fakeDatagram{}}
	client, err := New(dialer, environment)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if got := dialer.addresses(); !reflect.DeepEqual(got, []string{"\x00service-notify"}) {
		t.Fatalf("dialed addresses = %q, want abstract address", got)
	}
}

// FR-SYSD-14, NFR-SYSD-05
func TestClientRejectsInvalidSocketAddressesAndStillScrubsEnvironment(t *testing.T) {
	t.Parallel()

	for _, address := range []string{"", "relative.sock", "@", "/tmp/bad\nname", "/tmp/bad\x00name"} {
		address := address
		t.Run(strconv.Quote(address), func(t *testing.T) {
			t.Parallel()
			environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": address})
			dialer := &fakeDialer{datagram: &fakeDatagram{}}
			if _, err := New(dialer, environment); !errors.Is(err, ErrInvalidSocket) {
				t.Fatalf("New() = %v, want ErrInvalidSocket", err)
			}
			if got := dialer.addresses(); len(got) != 0 {
				t.Fatalf("dialed addresses = %q, want none", got)
			}
			if got := environment.unsetKeys(); !reflect.DeepEqual(got, []string{"NOTIFY_SOCKET"}) {
				t.Fatalf("unset keys = %q", got)
			}
		})
	}
}

// FR-SYSD-14, NFR-SYSD-05
func TestDisabledClientIsANoopAndScrubsNotifySocket(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(nil)
	dialer := &fakeDialer{datagram: &fakeDatagram{}}
	client, err := New(dialer, environment)
	if err != nil {
		t.Fatal(err)
	}
	if client.Enabled() {
		t.Fatal("Enabled() = true, want false")
	}
	if err := client.Ready(); err != nil {
		t.Fatalf("Ready() = %v", err)
	}
	if got := dialer.addresses(); len(got) != 0 {
		t.Fatalf("dialed addresses = %q, want none", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, []string{"NOTIFY_SOCKET"}) {
		t.Fatalf("unset keys = %q", got)
	}
}

// FR-SYSD-15
func TestClientRejectsMultilineOrInvalidStatusWithoutWriting(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	datagram := &fakeDatagram{}
	client, err := New(&fakeDialer{datagram: datagram}, environment)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	invalidUTF8 := string([]byte{utf8.RuneSelf})
	for _, status := range []string{"line one\nline two", "line one\rline two", "contains\x00nul", invalidUTF8} {
		if err := client.Status(status); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("Status(%q) = %v, want ErrInvalidState", status, err)
		}
	}
	if got := datagram.messages(); len(got) != 0 {
		t.Fatalf("datagrams = %q, want none", got)
	}
}

// FR-SYSD-15
func TestClientRejectsInvalidMainPID(t *testing.T) {
	t.Parallel()

	client, datagram := newEnabledClient(t, nil)
	for _, processID := range []int{-1, 0, int(^uint32(0)>>1) + 1} {
		if err := client.MainPID(processID); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("MainPID(%d) = %v, want ErrInvalidState", processID, err)
		}
	}
	if got := datagram.messages(); len(got) != 0 {
		t.Fatalf("datagrams = %q, want none", got)
	}
}

// FR-SYSD-15
func TestClientReportsShortDatagramWrites(t *testing.T) {
	t.Parallel()

	datagram := &fakeDatagram{writeLength: 1}
	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	client, err := New(&fakeDialer{datagram: datagram}, environment)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ready(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Ready() = %v, want io.ErrShortWrite", err)
	}
}

// FR-SYSD-15
func TestClientCloseIsIdempotent(t *testing.T) {
	t.Parallel()

	client, datagram := newEnabledClient(t, nil)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	if got := datagram.closeCount(); got != 1 {
		t.Fatalf("datagram close calls = %d, want 1", got)
	}
	if err := client.Ready(); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Ready() after Close = %v, want io.ErrClosedPipe", err)
	}
}

// FR-SYSD-16
func TestRunWatchdogUsesMatchingPIDAndHalfInterval(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		"NOTIFY_SOCKET": "/run/notify.sock",
		"WATCHDOG_USEC": "2000000",
		"WATCHDOG_PID":  strconv.Itoa(os.Getpid()),
	}
	environment := newFakeEnvironment(values)
	client, datagram := newEnabledClient(t, environment)
	clock := newFakeClock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- client.RunWatchdog(ctx, clock) }()

	ticker := clock.waitForTicker(t)
	if got, want := clock.interval(), time.Second; got != want {
		t.Fatalf("watchdog ticker interval = %s, want %s", got, want)
	}
	ticker.tick()
	datagram.waitForMessages(t, 1)
	if got := datagram.messages(); !reflect.DeepEqual(got, [][]byte{[]byte("WATCHDOG=1")}) {
		t.Fatalf("datagrams = %q", got)
	}

	cancel()
	if err := waitForResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunWatchdog() = %v, want context.Canceled", err)
	}
	if !ticker.stopped() {
		t.Fatal("watchdog ticker was not stopped")
	}
	wantUnset := []string{"NOTIFY_SOCKET", "WATCHDOG_USEC", "WATCHDOG_PID"}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, wantUnset) {
		t.Fatalf("unset keys = %q, want %q", got, wantUnset)
	}
}

// FR-SYSD-16
func TestRunWatchdogAllowsMissingPIDAndReturnsWriteFailure(t *testing.T) {
	t.Parallel()

	want := errors.New("send failed")
	environment := newFakeEnvironment(map[string]string{
		"NOTIFY_SOCKET": "/run/notify.sock",
		"WATCHDOG_USEC": "10",
	})
	datagram := &fakeDatagram{writeErr: want}
	client, err := New(&fakeDialer{datagram: datagram}, environment)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	result := make(chan error, 1)
	go func() { result <- client.RunWatchdog(context.Background(), clock) }()
	clock.waitForTicker(t).tick()
	if err := waitForResult(t, result); !errors.Is(err, want) {
		t.Fatalf("RunWatchdog() = %v, want %v", err, want)
	}
}

// FR-SYSD-16
func TestRunWatchdogDisablesForMismatchedPIDAndScrubsEnvironment(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"NOTIFY_SOCKET": "/run/notify.sock",
		"WATCHDOG_USEC": "1000",
		"WATCHDOG_PID":  strconv.Itoa(os.Getpid() + 1),
	})
	client, datagram := newEnabledClient(t, environment)
	clock := newFakeClock()
	if err := client.RunWatchdog(context.Background(), clock); err != nil {
		t.Fatal(err)
	}
	if clock.tickerCount() != 0 {
		t.Fatal("watchdog created a ticker for a mismatched PID")
	}
	if len(datagram.messages()) != 0 {
		t.Fatal("watchdog sent a datagram for a mismatched PID")
	}
	wantUnset := []string{"NOTIFY_SOCKET", "WATCHDOG_USEC", "WATCHDOG_PID"}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, wantUnset) {
		t.Fatalf("unset keys = %q, want %q", got, wantUnset)
	}
}

// FR-SYSD-16
func TestRunWatchdogRejectsInvalidEnvironmentAndAlwaysScrubs(t *testing.T) {
	t.Parallel()

	tests := []map[string]string{
		{"WATCHDOG_USEC": ""},
		{"WATCHDOG_USEC": "0"},
		{"WATCHDOG_USEC": "-1"},
		{"WATCHDOG_USEC": "not-a-number"},
		{"WATCHDOG_USEC": "18446744073709551615"},
		{"WATCHDOG_USEC": "1000", "WATCHDOG_PID": "invalid"},
		{"WATCHDOG_USEC": "1000", "WATCHDOG_PID": "0"},
	}
	for index, values := range tests {
		values := values
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			t.Parallel()
			values["NOTIFY_SOCKET"] = "/run/notify.sock"
			environment := newFakeEnvironment(values)
			client, _ := newEnabledClient(t, environment)
			if err := client.RunWatchdog(context.Background(), newFakeClock()); !errors.Is(err, ErrInvalidWatchdog) {
				t.Fatalf("RunWatchdog() = %v, want ErrInvalidWatchdog", err)
			}
			wantUnset := []string{"NOTIFY_SOCKET", "WATCHDOG_USEC", "WATCHDOG_PID"}
			if got := environment.unsetKeys(); !reflect.DeepEqual(got, wantUnset) {
				t.Fatalf("unset keys = %q, want %q", got, wantUnset)
			}
		})
	}
}

// FR-SYSD-16
func TestRunWatchdogWithoutConfigurationIsDisabledAndScrubbed(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	client, _ := newEnabledClient(t, environment)
	clock := newFakeClock()
	if err := client.RunWatchdog(context.Background(), clock); err != nil {
		t.Fatal(err)
	}
	if clock.tickerCount() != 0 {
		t.Fatal("watchdog created a ticker without WATCHDOG_USEC")
	}
	wantUnset := []string{"NOTIFY_SOCKET", "WATCHDOG_USEC", "WATCHDOG_PID"}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, wantUnset) {
		t.Fatalf("unset keys = %q, want %q", got, wantUnset)
	}
}

// FR-SYSD-16
func TestRunWatchdogStopsImmediatelyForCanceledContext(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"NOTIFY_SOCKET": "/run/notify.sock",
		"WATCHDOG_USEC": "1000",
	})
	client, _ := newEnabledClient(t, environment)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clock := newFakeClock()
	if err := client.RunWatchdog(ctx, clock); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunWatchdog() = %v, want context.Canceled", err)
	}
	if clock.tickerCount() != 0 {
		t.Fatal("watchdog created a ticker for an already-canceled context")
	}
}

// FR-SYSD-16
func TestRunWatchdogCancellationInterruptsBlockedWrite(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"NOTIFY_SOCKET": "/run/notify.sock",
		"WATCHDOG_USEC": "1000",
	})
	datagram := newBlockingDatagram()
	defer datagram.release()
	client, err := NewWithMonotonicClock(&fakeDialer{datagram: datagram}, environment, newFakeClock())
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- client.RunWatchdog(ctx, clock) }()

	clock.waitForTicker(t).tick()
	datagram.waitForWrite(t)
	cancel()
	if err := waitForResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunWatchdog() = %v, want context.Canceled", err)
	}
	if got := datagram.closeCount(); got != 1 {
		t.Fatalf("datagram close calls = %d, want 1", got)
	}
	if client.Enabled() {
		t.Fatal("Enabled() = true after watchdog cancellation")
	}
}

// FR-SYSD-15
func TestClientCloseInterruptsBlockedWrite(t *testing.T) {
	t.Parallel()

	datagram := newBlockingDatagram()
	defer datagram.release()
	client, err := NewWithMonotonicClock(
		&fakeDialer{datagram: datagram},
		newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"}),
		newFakeClock(),
	)
	if err != nil {
		t.Fatal(err)
	}
	writeResult := make(chan error, 1)
	go func() { writeResult <- client.Ready() }()
	datagram.waitForWrite(t)

	closeResult := make(chan error, 1)
	go func() { closeResult <- client.Close() }()
	if err := waitForResult(t, closeResult); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := waitForResult(t, writeResult); err == nil {
		t.Fatal("Ready() = nil after its transport was closed")
	}
}

// FR-SYSD-14, NFR-SYSD-05
func TestNewClosesDatagramWhenEnvironmentScrubbingFails(t *testing.T) {
	t.Parallel()

	want := errors.New("unset failed")
	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	environment.unsetErr["NOTIFY_SOCKET"] = want
	datagram := &fakeDatagram{}
	if _, err := New(&fakeDialer{datagram: datagram}, environment); !errors.Is(err, want) {
		t.Fatalf("New() = %v, want %v", err, want)
	}
	if got := datagram.closeCount(); got != 1 {
		t.Fatalf("datagram close calls = %d, want 1", got)
	}
}

// FR-SYSD-14, NFR-SYSD-05
func TestNewRejectsMissingDialedDatagramAfterScrubbing(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	if _, err := New(&fakeDialer{}, environment); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("New() = %v, want ErrInvalidClient", err)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, []string{"NOTIFY_SOCKET"}) {
		t.Fatalf("unset keys = %q", got)
	}
}

func newEnabledClient(t *testing.T, environment *fakeEnvironment) (*Client, *fakeDatagram) {
	t.Helper()
	if environment == nil {
		environment = newFakeEnvironment(map[string]string{"NOTIFY_SOCKET": "/run/notify.sock"})
	}
	datagram := &fakeDatagram{}
	client, err := New(&fakeDialer{datagram: datagram}, environment)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, datagram
}

type fakeEnvironment struct {
	mu       sync.Mutex
	values   map[string]string
	unset    []string
	unsetErr map[string]error
}

func newFakeEnvironment(values map[string]string) *fakeEnvironment {
	clone := make(map[string]string, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return &fakeEnvironment{values: clone, unsetErr: make(map[string]error)}
}

func (environment *fakeEnvironment) LookupEnv(key string) (string, bool) {
	environment.mu.Lock()
	defer environment.mu.Unlock()
	value, exists := environment.values[key]
	return value, exists
}

func (environment *fakeEnvironment) Unsetenv(key string) error {
	environment.mu.Lock()
	defer environment.mu.Unlock()
	environment.unset = append(environment.unset, key)
	delete(environment.values, key)
	return environment.unsetErr[key]
}

func (environment *fakeEnvironment) unsetKeys() []string {
	environment.mu.Lock()
	defer environment.mu.Unlock()
	return append([]string(nil), environment.unset...)
}

type fakeDialer struct {
	mu       sync.Mutex
	datagram Datagram
	err      error
	dialed   []string
}

func (dialer *fakeDialer) DialUnixgram(address string) (Datagram, error) {
	dialer.mu.Lock()
	defer dialer.mu.Unlock()
	dialer.dialed = append(dialer.dialed, address)
	return dialer.datagram, dialer.err
}

func (dialer *fakeDialer) addresses() []string {
	dialer.mu.Lock()
	defer dialer.mu.Unlock()
	return append([]string(nil), dialer.dialed...)
}

type fakeDatagram struct {
	mu          sync.Mutex
	writes      [][]byte
	writeLength int
	writeErr    error
	closeCalls  int
	written     chan struct{}
}

func (datagram *fakeDatagram) Write(message []byte) (int, error) {
	datagram.mu.Lock()
	datagram.writes = append(datagram.writes, append([]byte(nil), message...))
	length := len(message)
	if datagram.writeLength != 0 {
		length = datagram.writeLength
	}
	written := datagram.written
	datagram.mu.Unlock()
	if written != nil {
		select {
		case written <- struct{}{}:
		default:
		}
	}
	return length, datagram.writeErr
}

func (datagram *fakeDatagram) Close() error {
	datagram.mu.Lock()
	defer datagram.mu.Unlock()
	datagram.closeCalls++
	return nil
}

func (datagram *fakeDatagram) messages() [][]byte {
	datagram.mu.Lock()
	defer datagram.mu.Unlock()
	messages := make([][]byte, len(datagram.writes))
	for index, message := range datagram.writes {
		messages[index] = append([]byte(nil), message...)
	}
	return messages
}

func (datagram *fakeDatagram) closeCount() int {
	datagram.mu.Lock()
	defer datagram.mu.Unlock()
	return datagram.closeCalls
}

func (datagram *fakeDatagram) waitForMessages(t *testing.T, count int) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if len(datagram.messages()) >= count {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("received %d datagrams, want %d", len(datagram.messages()), count)
		}
	}
}

type fakeClock struct {
	mu               sync.Mutex
	tickers          []*fakeTicker
	delays           []time.Duration
	created          chan *fakeTicker
	monotonic        uint64
	monotonicErr     error
	monotonicReadCnt int
}

func newFakeClock() *fakeClock {
	return &fakeClock{created: make(chan *fakeTicker, 1)}
}

func (clock *fakeClock) NewTicker(interval time.Duration) Ticker {
	ticker := &fakeTicker{ticks: make(chan time.Time, 1)}
	clock.mu.Lock()
	clock.tickers = append(clock.tickers, ticker)
	clock.delays = append(clock.delays, interval)
	clock.mu.Unlock()
	clock.created <- ticker
	return ticker
}

func (clock *fakeClock) MonotonicMicroseconds() (uint64, error) {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.monotonicReadCnt++
	return clock.monotonic, clock.monotonicErr
}

func (clock *fakeClock) monotonicReadCount() int {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.monotonicReadCnt
}

func (clock *fakeClock) waitForTicker(t *testing.T) *fakeTicker {
	t.Helper()
	select {
	case ticker := <-clock.created:
		return ticker
	case <-time.After(time.Second):
		t.Fatal("watchdog did not create ticker")
		return nil
	}
}

func (clock *fakeClock) interval() time.Duration {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	if len(clock.delays) == 0 {
		return 0
	}
	return clock.delays[0]
}

func (clock *fakeClock) tickerCount() int {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return len(clock.tickers)
}

type fakeTicker struct {
	mu        sync.Mutex
	ticks     chan time.Time
	isStopped bool
}

func (ticker *fakeTicker) C() <-chan time.Time { return ticker.ticks }

func (ticker *fakeTicker) Stop() {
	ticker.mu.Lock()
	defer ticker.mu.Unlock()
	ticker.isStopped = true
}

func (ticker *fakeTicker) tick() { ticker.ticks <- time.Now() }

func (ticker *fakeTicker) stopped() bool {
	ticker.mu.Lock()
	defer ticker.mu.Unlock()
	return ticker.isStopped
}

func waitForResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("operation did not return")
		return nil
	}
}

type blockingDatagram struct {
	mu         sync.Mutex
	started    chan struct{}
	unblock    chan struct{}
	startOnce  sync.Once
	releaseOne sync.Once
	closed     int
}

func newBlockingDatagram() *blockingDatagram {
	return &blockingDatagram{started: make(chan struct{}), unblock: make(chan struct{})}
}

func (datagram *blockingDatagram) Write(message []byte) (int, error) {
	datagram.startOnce.Do(func() { close(datagram.started) })
	<-datagram.unblock
	return 0, io.ErrClosedPipe
}

func (datagram *blockingDatagram) Close() error {
	datagram.mu.Lock()
	datagram.closed++
	datagram.mu.Unlock()
	datagram.release()
	return nil
}

func (datagram *blockingDatagram) release() {
	datagram.releaseOne.Do(func() { close(datagram.unblock) })
}

func (datagram *blockingDatagram) waitForWrite(t *testing.T) {
	t.Helper()
	select {
	case <-datagram.started:
	case <-time.After(time.Second):
		t.Fatal("datagram write did not start")
	}
}

func (datagram *blockingDatagram) closeCount() int {
	datagram.mu.Lock()
	defer datagram.mu.Unlock()
	return datagram.closed
}
