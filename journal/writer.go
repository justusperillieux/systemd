// Package journal writes structured entries using systemd's Journal Native
// Protocol.
package journal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
)

const (
	// SocketPath is the native journald datagram socket.
	SocketPath = "/run/systemd/journal/socket"
	// MaxFieldNameBytes follows the journal's field-name limit.
	MaxFieldNameBytes = 64
	// MaxEntryBytes is this package's defensive bound for one encoded entry.
	MaxEntryBytes = 1 << 20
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
	mu     sync.Mutex
	writer io.Writer
	closer io.Closer
	closed bool
}

// NewWriter constructs a journal writer over an injected datagram writer. If
// the writer also implements io.Closer, Writer owns and closes it.
func NewWriter(writer io.Writer) (*Writer, error) {
	if writer == nil {
		return nil, ErrInvalidWriter
	}
	result := &Writer{writer: writer}
	if closer, ok := writer.(io.Closer); ok {
		result.closer = closer
	}
	return result, nil
}

// Send validates, encodes, and writes a structured journal entry. Field order
// and repeated field names are preserved.
func (writer *Writer) Send(fields ...Field) error {
	entry, err := encodeEntry(fields)
	if err != nil {
		return err
	}

	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.closed {
		return io.ErrClosedPipe
	}
	written, writeErr := writer.writer.Write(entry)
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
func (writer *Writer) Close() error {
	if writer == nil {
		return nil
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.closed {
		return nil
	}
	writer.closed = true
	if writer.closer == nil {
		return nil
	}
	return writer.closer.Close()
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
