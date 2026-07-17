// Package journal writes structured entries using systemd's Journal Native
// Protocol.
package journal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"
)

const (
	// SocketPath is the native journald datagram socket.
	SocketPath = "/run/systemd/journal/socket"
	// MaxFieldNameBytes follows the journal's field-name limit.
	MaxFieldNameBytes = 64
	// MaxEntryBytes bounds the datagram-only subset to a transport-safe 64 KiB.
	// Larger native entries require journald's sealed-memfd fallback, which this
	// package does not implement.
	MaxEntryBytes = 64 << 10
	// SendBufferBytes is the best-effort Linux Unix-datagram write buffer size.
	SendBufferBytes = 8 << 20
	// MaxFieldValueBytes leaves room in MaxEntryBytes for a maximum-length
	// field name and binary framing.
	MaxFieldValueBytes = MaxEntryBytes - MaxFieldNameBytes - 10
)

var (
	// ErrInvalidWriter reports a missing journal datagram writer.
	ErrInvalidWriter = errors.New("systemd journal: invalid writer")
	// ErrInvalidField reports a field name outside the Journal Native Protocol
	// user-field alphabet.
	ErrInvalidField = errors.New("systemd journal: invalid field")
	// ErrInvalidEntry reports an entry without fields.
	ErrInvalidEntry = errors.New("systemd journal: invalid entry")
	// ErrEntryTooLarge reports a value or encoded entry beyond package bounds.
	ErrEntryTooLarge = errors.New("systemd journal: entry too large")
)

// Field is one journal field. Values are arbitrary bytes and repeated names
// are preserved.
type Field struct {
	Name  string
	Value []byte
}

// Writer emits exactly one datagram per entry and implements io.Writer by
// encoding each write as a MESSAGE field.
type Writer struct {
	stateMu   sync.Mutex
	writeMu   sync.Mutex
	writer    io.Writer
	closer    io.Closer
	closed    bool
	closeDone chan struct{}
	closeErr  error
}

// NewWriter constructs a journal writer over an injected datagram writer. If
// the writer also implements io.Closer, Writer owns and closes it. Such a
// Close must be safe concurrently with Write and interrupt a blocked Write.
func NewWriter(writer io.Writer) (*Writer, error) {
	if nilWriter(writer) {
		return nil, ErrInvalidWriter
	}
	result := &Writer{writer: writer}
	if closer, ok := writer.(io.Closer); ok {
		result.closer = closer
	}
	return result, nil
}

// Send validates, encodes, and writes a structured journal entry. Field order
// and repeated field names are preserved. Kernel transport and congestion
// errors may still be returned for otherwise valid entries.
func (writer *Writer) Send(fields ...Field) error {
	entry, err := encodeEntry(fields)
	if err != nil {
		return err
	}

	writer.writeMu.Lock()
	defer writer.writeMu.Unlock()
	writer.stateMu.Lock()
	if writer.closed {
		writer.stateMu.Unlock()
		return io.ErrClosedPipe
	}
	sink := writer.writer
	writer.stateMu.Unlock()
	written, writeErr := sink.Write(entry)
	if written != len(entry) {
		return errors.Join(writeErr, io.ErrShortWrite)
	}
	return writeErr
}

// Write sends message as a binary-safe MESSAGE field.
func (writer *Writer) Write(message []byte) (int, error) {
	if err := writer.Send(Field{Name: "MESSAGE", Value: message}); err != nil {
		return 0, err
	}
	return len(message), nil
}

// Close closes an owned underlying writer once and prevents further entries.
// Concurrent and repeated callers wait for and receive the same close result.
func (writer *Writer) Close() error {
	if writer == nil {
		return nil
	}
	writer.stateMu.Lock()
	if writer.closed {
		closeDone := writer.closeDone
		writer.stateMu.Unlock()
		<-closeDone
		writer.stateMu.Lock()
		defer writer.stateMu.Unlock()
		return writer.closeErr
	}
	writer.closed = true
	writer.closeDone = make(chan struct{})
	closeDone := writer.closeDone
	closer := writer.closer
	writer.stateMu.Unlock()
	var closeErr error
	if closer != nil {
		closeErr = closer.Close()
	}
	writer.stateMu.Lock()
	writer.closeErr = closeErr
	close(closeDone)
	writer.stateMu.Unlock()
	return closeErr
}

func nilWriter(writer io.Writer) bool {
	if writer == nil {
		return true
	}
	value := reflect.ValueOf(writer)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return value.IsNil()
	default:
		return false
	}
}

func encodeEntry(fields []Field) ([]byte, error) {
	if len(fields) == 0 {
		return nil, ErrInvalidEntry
	}
	encodedLength := 0
	for _, field := range fields {
		if !validFieldName(field.Name) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidField, field.Name)
		}
		if len(field.Value) > MaxFieldValueBytes {
			return nil, fmt.Errorf("%w: field %q exceeds %d bytes", ErrEntryTooLarge, field.Name, MaxFieldValueBytes)
		}
		fieldLength := len(field.Name) + 2 + len(field.Value)
		if bytes.IndexByte(field.Value, '\n') >= 0 {
			fieldLength += 8
		}
		if fieldLength > MaxEntryBytes-encodedLength {
			return nil, fmt.Errorf("%w: encoded entry exceeds %d bytes", ErrEntryTooLarge, MaxEntryBytes)
		}
		encodedLength += fieldLength
	}

	entry := make([]byte, 0, encodedLength)
	for _, field := range fields {
		entry = append(entry, field.Name...)
		if bytes.IndexByte(field.Value, '\n') < 0 {
			entry = append(entry, '=')
			entry = append(entry, field.Value...)
			entry = append(entry, '\n')
			continue
		}
		entry = append(entry, '\n')
		lengthStart := len(entry)
		entry = append(entry, make([]byte, 8)...)
		binary.LittleEndian.PutUint64(entry[lengthStart:], uint64(len(field.Value)))
		entry = append(entry, field.Value...)
		entry = append(entry, '\n')
	}
	return entry, nil
}

func validFieldName(name string) bool {
	if name == "" || len(name) > MaxFieldNameBytes || name[0] == '_' || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	for index := 0; index < len(name); index++ {
		character := name[index]
		if (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '_' {
			return false
		}
	}
	return true
}
