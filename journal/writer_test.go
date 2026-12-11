package journal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// FR-SYSD-17
func TestWriterEncodesStructuredFieldsInOrder(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	fields := []Field{
		{Name: "MESSAGE", Value: []byte("ready")},
		{Name: "PRIORITY", Value: []byte("5")},
		{Name: "TAG", Value: []byte("first")},
		{Name: "TAG", Value: []byte("second")},
	}
	if err := writer.Send(fields...); err != nil {
		t.Fatal(err)
	}
	want := []byte("MESSAGE=ready\nPRIORITY=5\nTAG=first\nTAG=second\n")
	if got := sink.datagrams(); !reflect.DeepEqual(got, [][]byte{want}) {
		t.Fatalf("datagrams = %q, want %q", got, [][]byte{want})
	}
}

// FR-SYSD-17
func TestWriterUsesNativeBinaryEncodingForNewlines(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	value := []byte{'a', '\n', 0, 'b', 0xff}
	if err := writer.Send(Field{Name: "MESSAGE", Value: value}); err != nil {
		t.Fatal(err)
	}

	want := append([]byte("MESSAGE\n"), littleEndianLength(len(value))...)
	want = append(want, value...)
	want = append(want, '\n')
	if got := sink.datagrams(); !reflect.DeepEqual(got, [][]byte{want}) {
		t.Fatalf("datagrams = %v, want %v", got, [][]byte{want})
	}
}

// FR-SYSD-17
func TestWriterPreservesNULInSimpleFieldEncoding(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	value := []byte{'a', 0, 'b'}
	if err := writer.Send(Field{Name: "BINARY", Value: value}); err != nil {
		t.Fatal(err)
	}
	want := append([]byte("BINARY="), value...)
	want = append(want, '\n')
	if got := sink.datagrams(); !reflect.DeepEqual(got, [][]byte{want}) {
		t.Fatalf("datagrams = %v, want %v", got, [][]byte{want})
	}
}

// FR-SYSD-17
func TestWriterImplementsIOWriterAsMESSAGE(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	var output io.Writer = writer
	message := []byte("first line\nsecond line\x00")
	written, err := output.Write(message)
	if err != nil {
		t.Fatal(err)
	}
	if written != len(message) {
		t.Fatalf("Write() = %d bytes, want %d", written, len(message))
	}
	want := append([]byte("MESSAGE\n"), littleEndianLength(len(message))...)
	want = append(want, message...)
	want = append(want, '\n')
	if got := sink.datagrams(); !reflect.DeepEqual(got, [][]byte{want}) {
		t.Fatalf("datagrams = %v, want %v", got, [][]byte{want})
	}
}

// FR-SYSD-17
func TestWriterRejectsInvalidFieldNamesWithoutWriting(t *testing.T) {
	t.Parallel()

	tooLong := bytes.Repeat([]byte{'A'}, MaxFieldNameBytes+1)
	invalid := []string{
		"",
		"_PID",
		"9FIELD",
		"lowercase",
		"HAS-DASH",
		"HAS=EQUALS",
		"HAS\nNEWLINE",
		string([]byte{'A', 0xff}),
		string(tooLong),
	}
	for _, name := range invalid {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &fakeWriter{}
			writer, err := NewWriter(sink)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Send(Field{Name: name, Value: []byte("value")}); !errors.Is(err, ErrInvalidField) {
				t.Fatalf("Send() = %v, want ErrInvalidField", err)
			}
			if got := sink.datagrams(); len(got) != 0 {
				t.Fatalf("datagrams = %v, want none", got)
			}
		})
	}
}

// FR-SYSD-17
func TestWriterAcceptsMaximumSizedBinaryField(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	value := make([]byte, MaxFieldValueBytes)
	value[0] = '\n'
	name := strings.Repeat("A", MaxFieldNameBytes)
	if err := writer.Send(Field{Name: name, Value: value}); err != nil {
		t.Fatalf("Send(maximum field) = %v", err)
	}
	datagrams := sink.datagrams()
	if len(datagrams) != 1 {
		t.Fatalf("encoded maximum field has %d datagrams, want one", len(datagrams))
	}
	if len(datagrams[0]) != MaxEntryBytes {
		t.Fatalf("encoded maximum field has %d bytes, want %d", len(datagrams[0]), MaxEntryBytes)
	}
}

// FR-SYSD-17
func TestWriterAcceptsDocumentedUserFieldAlphabet(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	name := "FIELD_09"
	if err := writer.Send(Field{Name: name}); err != nil {
		t.Fatal(err)
	}
	if got := sink.datagrams(); !reflect.DeepEqual(got, [][]byte{[]byte("FIELD_09=\n")}) {
		t.Fatalf("datagrams = %q", got)
	}
}

// FR-SYSD-17
func TestWriterEnforcesFieldAndEntrySizeBounds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		fields []Field
	}{
		{
			name:   "field value",
			fields: []Field{{Name: "MESSAGE", Value: make([]byte, MaxFieldValueBytes+1)}},
		},
		{
			name: "whole entry",
			fields: []Field{
				{Name: "FIRST", Value: make([]byte, MaxEntryBytes/2)},
				{Name: "SECOND", Value: make([]byte, MaxEntryBytes/2)},
			},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := &fakeWriter{}
			writer, err := NewWriter(sink)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Send(test.fields...); !errors.Is(err, ErrEntryTooLarge) {
				t.Fatalf("Send() = %v, want ErrEntryTooLarge", err)
			}
			if len(sink.datagrams()) != 0 {
				t.Fatal("oversized entry was written")
			}
		})
	}
}

// FR-SYSD-17
func TestWriterRejectsEmptyEntryAndNilSink(t *testing.T) {
	t.Parallel()

	if _, err := NewWriter(nil); !errors.Is(err, ErrInvalidWriter) {
		t.Fatalf("NewWriter(nil) = %v, want ErrInvalidWriter", err)
	}
	var typedNil *fakeWriter
	if _, err := NewWriter(typedNil); !errors.Is(err, ErrInvalidWriter) {
		t.Fatalf("NewWriter(typed nil) = %v, want ErrInvalidWriter", err)
	}
	writer, err := NewWriter(&fakeWriter{})
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Send(); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("Send() = %v, want ErrInvalidEntry", err)
	}
}

// FR-SYSD-18, NFR-SYSD-01
func TestWriterReportsShortDatagramWrites(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{writeLength: 1}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Send(Field{Name: "MESSAGE", Value: []byte("ready")}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Send() = %v, want io.ErrShortWrite", err)
	}
}

// FR-SYSD-18, NFR-SYSD-01
func TestWriterCloseIsIdempotentAndPreventsFurtherWrites(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	if got := sink.closeCount(); got != 1 {
		t.Fatalf("sink close calls = %d, want 1", got)
	}
	if _, err := writer.Write([]byte("after close")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write() after Close = %v, want io.ErrClosedPipe", err)
	}
}

// FR-SYSD-18, NFR-SYSD-01
func TestWriterCloseInterruptsBlockedSend(t *testing.T) {
	t.Parallel()

	sink := newBlockingWriter()
	defer sink.release()
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	sendResult := make(chan error, 1)
	go func() {
		sendResult <- writer.Send(Field{Name: "MESSAGE", Value: []byte("blocked")})
	}()
	sink.waitForWrite(t)

	closeResult := make(chan error, 1)
	go func() { closeResult <- writer.Close() }()
	if err := waitForWriterResult(t, closeResult); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := waitForWriterResult(t, sendResult); err == nil {
		t.Fatal("Send() = nil after its transport was closed")
	}
	if got := sink.closeCount(); got != 1 {
		t.Fatalf("sink close calls = %d, want 1", got)
	}
}

// FR-SYSD-18, NFR-SYSD-01
func TestWriterCloseSharesOneStoredResultWithEveryCaller(t *testing.T) {
	t.Parallel()

	want := errors.New("close failed")
	sink := newBlockingCloseWriter(want)
	defer sink.release()
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	firstResult := make(chan error, 1)
	go func() { firstResult <- writer.Close() }()
	sink.waitForClose(t)

	secondResult := make(chan error, 1)
	go func() { secondResult <- writer.Close() }()
	var secondErr error
	secondReturnedEarly := false
	select {
	case secondErr = <-secondResult:
		secondReturnedEarly = true
	case <-time.After(25 * time.Millisecond):
	}
	sink.release()
	firstErr := waitForWriterResult(t, firstResult)
	if !secondReturnedEarly {
		secondErr = waitForWriterResult(t, secondResult)
	}
	if secondReturnedEarly {
		t.Fatal("concurrent Close returned before the underlying close completed")
	}
	if !errors.Is(firstErr, want) || !errors.Is(secondErr, want) {
		t.Fatalf("concurrent Close results = (%v, %v), want %v", firstErr, secondErr, want)
	}
	if err := writer.Close(); !errors.Is(err, want) {
		t.Fatalf("repeated Close() = %v, want stored %v", err, want)
	}
	if got := sink.closeCount(); got != 1 {
		t.Fatalf("underlying close calls = %d, want 1", got)
	}
}

// FR-SYSD-18, NFR-SYSD-01
func TestWriterSerializesConcurrentEntriesAsWholeDatagrams(t *testing.T) {
	t.Parallel()

	sink := &fakeWriter{}
	writer, err := NewWriter(sink)
	if err != nil {
		t.Fatal(err)
	}
	const writers = 32
	var wait sync.WaitGroup
	wait.Add(writers)
	for index := 0; index < writers; index++ {
		go func() {
			defer wait.Done()
			if err := writer.Send(Field{Name: "MESSAGE", Value: []byte("one entry")}); err != nil {
				t.Errorf("Send() = %v", err)
			}
		}()
	}
	wait.Wait()
	got := sink.datagrams()
	if len(got) != writers {
		t.Fatalf("datagram count = %d, want %d", len(got), writers)
	}
	for _, datagram := range got {
		if !bytes.Equal(datagram, []byte("MESSAGE=one entry\n")) {
			t.Fatalf("partial datagram = %q", datagram)
		}
	}
}

func littleEndianLength(length int) []byte {
	encoded := make([]byte, 8)
	binary.LittleEndian.PutUint64(encoded, uint64(length))
	return encoded
}

type fakeWriter struct {
	mu          sync.Mutex
	writes      [][]byte
	writeLength int
	writeErr    error
	closeCalls  int
}

type blockingWriter struct {
	mu          sync.Mutex
	started     chan struct{}
	unblock     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	closeCalls  int
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{started: make(chan struct{}), unblock: make(chan struct{})}
}

func (writer *blockingWriter) Write(entry []byte) (int, error) {
	writer.startOnce.Do(func() { close(writer.started) })
	<-writer.unblock
	return 0, io.ErrClosedPipe
}

func (writer *blockingWriter) Close() error {
	writer.mu.Lock()
	writer.closeCalls++
	writer.mu.Unlock()
	writer.release()
	return nil
}

func (writer *blockingWriter) release() {
	writer.releaseOnce.Do(func() { close(writer.unblock) })
}

func (writer *blockingWriter) waitForWrite(t *testing.T) {
	t.Helper()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("journal write did not start")
	}
}

func (writer *blockingWriter) closeCount() int {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.closeCalls
}

func waitForWriterResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("journal operation did not return")
		return nil
	}
}

type blockingCloseWriter struct {
	mu          sync.Mutex
	started     chan struct{}
	unblock     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	closeCalls  int
	closeErr    error
}

func newBlockingCloseWriter(closeErr error) *blockingCloseWriter {
	return &blockingCloseWriter{
		started:  make(chan struct{}),
		unblock:  make(chan struct{}),
		closeErr: closeErr,
	}
}

func (writer *blockingCloseWriter) Write(entry []byte) (int, error) { return len(entry), nil }

func (writer *blockingCloseWriter) Close() error {
	writer.mu.Lock()
	writer.closeCalls++
	writer.mu.Unlock()
	writer.startOnce.Do(func() { close(writer.started) })
	<-writer.unblock
	return writer.closeErr
}

func (writer *blockingCloseWriter) release() {
	writer.releaseOnce.Do(func() { close(writer.unblock) })
}

func (writer *blockingCloseWriter) waitForClose(t *testing.T) {
	t.Helper()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("underlying close did not start")
	}
}

func (writer *blockingCloseWriter) closeCount() int {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.closeCalls
}

func (writer *fakeWriter) Write(datagram []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	writer.writes = append(writer.writes, append([]byte(nil), datagram...))
	length := len(datagram)
	if writer.writeLength != 0 {
		length = writer.writeLength
	}
	return length, writer.writeErr
}

func (writer *fakeWriter) Close() error {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	writer.closeCalls++
	return nil
}

func (writer *fakeWriter) datagrams() [][]byte {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	result := make([][]byte, len(writer.writes))
	for index, datagram := range writer.writes {
		result[index] = append([]byte(nil), datagram...)
	}
	return result
}

func (writer *fakeWriter) closeCount() int {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.closeCalls
}
