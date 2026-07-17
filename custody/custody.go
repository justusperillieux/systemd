// Package custody owns named file descriptors and creates independent,
// close-on-exec copies for safe handoff between components.
package custody

import (
	"errors"
	"fmt"
	"slices"
	"sync"
)

// MaxDescriptorNameBytes is systemd's maximum activation descriptor-name
// length.
const MaxDescriptorNameBytes = 255

var (
	// ErrInvalidDescriptor reports an invalid descriptor number or activation
	// name.
	ErrInvalidDescriptor = errors.New("systemd custody: invalid descriptor")
	// ErrInvalidOperations reports missing descriptor operations.
	ErrInvalidOperations = errors.New("systemd custody: invalid descriptor operations")
	// ErrClosed reports an operation on a closed descriptor set.
	ErrClosed = errors.New("systemd custody: descriptor set is closed")
)

// Descriptor associates a stable activation name with an open file
// descriptor. Descriptor numbers returned by Set.Descriptors are borrowed,
// remain valid only for the Set lifetime, and must not be closed by callers.
type Descriptor struct {
	Name   string
	Number int
}

// Operations isolates the operating-system descriptor operations required by
// Set. DuplicateCloexec must return an independently owned descriptor with
// close-on-exec already enabled.
type Operations interface {
	DuplicateCloexec(descriptor int) (int, error)
	Close(descriptor int) error
}

// Set owns a collection of named descriptors. A Set must not be copied after
// first use.
type Set struct {
	mu          sync.Mutex
	operations  Operations
	descriptors []Descriptor
	closed      bool
}

// Adopt takes ownership of descriptors if validation succeeds. On failure,
// the caller retains ownership of every supplied descriptor.
func Adopt(operations Operations, descriptors []Descriptor) (*Set, error) {
	if operations == nil {
		return nil, ErrInvalidOperations
	}
	if err := Validate(descriptors); err != nil {
		return nil, err
	}
	return &Set{
		operations:  operations,
		descriptors: slices.Clone(descriptors),
	}, nil
}

// Duplicate creates and owns close-on-exec copies of descriptors. The caller
// retains ownership of the source descriptors. Any partial copies are closed
// before an error is returned.
func Duplicate(operations Operations, descriptors []Descriptor) (*Set, error) {
	if operations == nil {
		return nil, ErrInvalidOperations
	}
	if err := Validate(descriptors); err != nil {
		return nil, err
	}
	return duplicateDescriptors(operations, descriptors)
}

// Descriptors returns an independently allocated metadata snapshot. Its
// descriptor numbers remain borrowed from the Set; use Duplicate to obtain an
// independently owned Set.
func (set *Set) Descriptors() []Descriptor {
	if set == nil {
		return nil
	}
	set.mu.Lock()
	defer set.mu.Unlock()
	return slices.Clone(set.descriptors)
}

// Len returns the number of descriptors currently owned by the set.
func (set *Set) Len() int {
	if set == nil {
		return 0
	}
	set.mu.Lock()
	defer set.mu.Unlock()
	return len(set.descriptors)
}

// Duplicate creates an independent close-on-exec copy of the set. A close
// cannot race past the duplication of the source descriptors.
func (set *Set) Duplicate() (*Set, error) {
	if set == nil {
		return nil, ErrClosed
	}
	set.mu.Lock()
	defer set.mu.Unlock()
	if set.closed {
		return nil, ErrClosed
	}
	return duplicateDescriptors(set.operations, set.descriptors)
}

// Close releases every owned descriptor once. It attempts all closes and
// joins their errors.
func (set *Set) Close() error {
	if set == nil {
		return nil
	}
	set.mu.Lock()
	if set.closed {
		set.mu.Unlock()
		return nil
	}
	set.closed = true
	descriptors := set.descriptors
	set.descriptors = nil
	operations := set.operations
	set.mu.Unlock()

	return closeDescriptors(operations, descriptors)
}

func duplicateDescriptors(operations Operations, descriptors []Descriptor) (*Set, error) {
	duplicates := make([]Descriptor, 0, len(descriptors))
	sources := make(map[int]struct{}, len(descriptors))
	for _, descriptor := range descriptors {
		sources[descriptor.Number] = struct{}{}
	}
	seen := make(map[int]struct{}, len(descriptors))
	for _, descriptor := range descriptors {
		number, err := operations.DuplicateCloexec(descriptor.Number)
		if err != nil {
			return nil, errors.Join(err, closeDescriptors(operations, duplicates))
		}
		if number < 0 {
			err = fmt.Errorf("%w: duplicator returned negative descriptor", ErrInvalidDescriptor)
			return nil, errors.Join(err, closeDescriptors(operations, duplicates))
		}
		if _, isSource := sources[number]; isSource {
			err = fmt.Errorf("%w: duplicator returned source descriptor %d", ErrInvalidDescriptor, number)
			return nil, errors.Join(err, closeDescriptors(operations, duplicates))
		}
		if _, exists := seen[number]; exists {
			err = fmt.Errorf("%w: duplicator returned descriptor %d more than once", ErrInvalidDescriptor, number)
			return nil, errors.Join(err, closeDescriptors(operations, duplicates))
		}
		seen[number] = struct{}{}
		duplicates = append(duplicates, Descriptor{Name: descriptor.Name, Number: number})
	}
	return &Set{operations: operations, descriptors: duplicates}, nil
}

func closeDescriptors(operations Operations, descriptors []Descriptor) error {
	var result error
	for _, descriptor := range descriptors {
		result = errors.Join(result, operations.Close(descriptor.Number))
	}
	return result
}

// Validate checks descriptor numbers and systemd activation names without
// taking ownership of any descriptor.
func Validate(descriptors []Descriptor) error {
	seen := make(map[int]struct{}, len(descriptors))
	for _, descriptor := range descriptors {
		if descriptor.Number < 0 {
			return fmt.Errorf("%w: negative descriptor", ErrInvalidDescriptor)
		}
		if _, exists := seen[descriptor.Number]; exists {
			return fmt.Errorf("%w: descriptor %d appears more than once", ErrInvalidDescriptor, descriptor.Number)
		}
		seen[descriptor.Number] = struct{}{}
		if !validDescriptorName(descriptor.Name) {
			return fmt.Errorf("%w: invalid name %q", ErrInvalidDescriptor, descriptor.Name)
		}
	}
	return nil
}

func validDescriptorName(name string) bool {
	if len(name) > MaxDescriptorNameBytes {
		return false
	}
	for index := 0; index < len(name); index++ {
		character := name[index]
		if character < ' ' || character >= 127 || character == ':' {
			return false
		}
	}
	return true
}
