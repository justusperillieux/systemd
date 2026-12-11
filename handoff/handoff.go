// Package handoff transfers systemd unit and descriptor metadata through
// lifecycle artifacts and safely adopts independent descriptor copies.
package handoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sync"

	lifecycle "github.com/justusperillieux/lifecycle"
	lifecyclehandoff "github.com/justusperillieux/lifecycle/handoff"

	systemd "github.com/justusperillieux/systemd"
	"github.com/justusperillieux/systemd/custody"
)

const (
	// MediaType identifies canonical systemd handoff snapshots.
	MediaType = "application/vnd.justusperillieux.systemd-handoff+json"
	// SchemaVersion is the handoff document version supported by this package.
	SchemaVersion uint64 = 1

	maxProcessIdentifier = int64(1<<31 - 1)
)

var (
	// ErrInvalidSnapshot reports malformed unit or descriptor metadata.
	ErrInvalidSnapshot = errors.New("systemd handoff: invalid snapshot")
	// ErrUnsupportedVersion reports a handoff schema this package cannot adopt.
	ErrUnsupportedVersion = errors.New("systemd handoff: unsupported version")
	// ErrUnitStateMismatch reports that the live unit no longer matches the
	// exported state.
	ErrUnitStateMismatch = errors.New("systemd handoff: unit state mismatch")
	// ErrDescriptorMismatch reports that a duplicated descriptor has a
	// different device or inode from its exported identity.
	ErrDescriptorMismatch = errors.New("systemd handoff: descriptor identity mismatch")
	// ErrInvalidAdopter reports a missing state reader or descriptor operation.
	ErrInvalidAdopter = errors.New("systemd handoff: invalid adopter")
)

// DescriptorIdentity is the stable device and inode identity returned by
// fstat-like descriptor inspection.
type DescriptorIdentity struct {
	Device uint64
	Inode  uint64
}

// DescriptorSnapshot records a source descriptor and its exported identity.
// Number remains metadata only; adopted descriptors use independently
// duplicated numbers exposed through Adoption.Descriptors.
type DescriptorSnapshot struct {
	Name     string
	Number   int
	Identity DescriptorIdentity
}

// Snapshot is canonical serializable metadata for a unit handoff. It never
// owns live descriptors.
type Snapshot struct {
	Unit        systemd.UnitState
	JobCursor   uint64
	Descriptors []DescriptorSnapshot
	SenderPID   int
}

// Validate checks all unit, process, and descriptor metadata without touching
// the live unit or descriptors.
func (snapshot Snapshot) Validate() error {
	if err := snapshot.Unit.Validate(); err != nil {
		return fmt.Errorf("%w: unit: %w", ErrInvalidSnapshot, err)
	}
	if snapshot.SenderPID <= 0 || int64(snapshot.SenderPID) > maxProcessIdentifier {
		return fmt.Errorf("%w: sender PID %d", ErrInvalidSnapshot, snapshot.SenderPID)
	}

	descriptors := make([]custody.Descriptor, len(snapshot.Descriptors))
	for index, descriptor := range snapshot.Descriptors {
		if descriptor.Number > int(maxProcessIdentifier) {
			return fmt.Errorf("%w: descriptor %d exceeds signed 32-bit range", ErrInvalidSnapshot, descriptor.Number)
		}
		descriptors[index] = custody.Descriptor{Name: descriptor.Name, Number: descriptor.Number}
	}
	if err := custody.Validate(descriptors); err != nil {
		return fmt.Errorf("%w: descriptors: %w", ErrInvalidSnapshot, err)
	}
	return nil
}

// Exporter creates canonical lifecycle artifacts from systemd snapshots.
type Exporter struct{}

// NewExporter creates a stateless snapshot exporter.
func NewExporter() *Exporter {
	return &Exporter{}
}

// Export validates and encodes snapshot without retaining or mutating it.
func (*Exporter) Export(ctx context.Context, snapshot Snapshot) (lifecyclehandoff.Artifact, error) {
	if err := context.Cause(ctx); err != nil {
		return lifecyclehandoff.Artifact{}, err
	}
	if err := snapshot.Validate(); err != nil {
		return lifecyclehandoff.Artifact{}, fmt.Errorf("%w: %w", lifecycle.ErrInvalidArtifact, err)
	}

	canonical := canonicalSnapshot(snapshot)
	data, err := json.Marshal(encodeSnapshot(canonical))
	if err != nil {
		return lifecyclehandoff.Artifact{}, fmt.Errorf("%w: encode systemd handoff: %w", lifecycle.ErrInvalidArtifact, err)
	}
	if err := context.Cause(ctx); err != nil {
		return lifecyclehandoff.Artifact{}, err
	}
	artifact, err := lifecyclehandoff.NewArtifact(MediaType, SchemaVersion, data, nil)
	if err != nil {
		return lifecyclehandoff.Artifact{}, fmt.Errorf("create systemd handoff: %w", err)
	}
	return artifact, nil
}

// StateReader supplies the live state used to guard adoption against stale
// snapshots.
type StateReader interface {
	State(context.Context, systemd.UnitName) (systemd.UnitState, error)
}

// DescriptorOperations combines descriptor duplication and close operations
// with fstat-like identity inspection.
type DescriptorOperations interface {
	custody.Operations
	Identity(descriptor int) (DescriptorIdentity, error)
}

// Adopter validates handoff artifacts against live unit and descriptor state.
type Adopter struct {
	stateReader StateReader
	operations  DescriptorOperations
}

// NewAdopter creates an adopter with explicit live-state boundaries.
func NewAdopter(stateReader StateReader, operations DescriptorOperations) (*Adopter, error) {
	if isNilCollaborator(stateReader) {
		return nil, fmt.Errorf("%w: nil state reader", ErrInvalidAdopter)
	}
	if isNilCollaborator(operations) {
		return nil, fmt.Errorf("%w: nil descriptor operations", ErrInvalidAdopter)
	}
	return &Adopter{stateReader: stateReader, operations: operations}, nil
}

// Adopt validates the artifact before any side effects, compares live state,
// then returns an Adoption that exclusively owns close-on-exec duplicates.
func (adopter *Adopter) Adopt(ctx context.Context, artifact lifecyclehandoff.Artifact) (*Adoption, error) {
	if adopter == nil || isNilCollaborator(adopter.stateReader) || isNilCollaborator(adopter.operations) {
		return nil, ErrInvalidAdopter
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := artifact.Validate(); err != nil {
		return nil, fmt.Errorf("validate systemd handoff: %w", err)
	}
	if artifact.MediaType != MediaType {
		return nil, fmt.Errorf("%w: media type %q", lifecycle.ErrInvalidArtifact, artifact.MediaType)
	}
	if artifact.Version != SchemaVersion {
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedVersion, artifact.Version)
	}

	snapshot, err := decodeSnapshot(artifact.Data)
	if err != nil {
		return nil, err
	}
	if err := snapshot.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", lifecycle.ErrInvalidArtifact, err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}

	live, err := adopter.stateReader.State(ctx, snapshot.Unit.Name)
	if err != nil {
		return nil, fmt.Errorf("read live unit state: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if err := live.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid live state: %w", ErrUnitStateMismatch, err)
	}
	if live != snapshot.Unit {
		return nil, fmt.Errorf("%w: exported %#v, live %#v", ErrUnitStateMismatch, snapshot.Unit, live)
	}

	sources := make([]custody.Descriptor, len(snapshot.Descriptors))
	for index, descriptor := range snapshot.Descriptors {
		sources[index] = custody.Descriptor{Name: descriptor.Name, Number: descriptor.Number}
	}
	duplicates, err := custody.Duplicate(adopter.operations, sources)
	if err != nil {
		return nil, fmt.Errorf("duplicate systemd handoff descriptors: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, closeAfterFailure(duplicates, err)
	}

	adoptedDescriptors := duplicates.Descriptors()
	for index, descriptor := range adoptedDescriptors {
		if err := context.Cause(ctx); err != nil {
			return nil, closeAfterFailure(duplicates, err)
		}
		identity, err := adopter.operations.Identity(descriptor.Number)
		if err != nil {
			return nil, closeAfterFailure(duplicates, fmt.Errorf("inspect descriptor %q: %w", descriptor.Name, err))
		}
		if err := context.Cause(ctx); err != nil {
			return nil, closeAfterFailure(duplicates, err)
		}
		if identity != snapshot.Descriptors[index].Identity {
			mismatch := fmt.Errorf("%w: descriptor %q expected %#v, got %#v", ErrDescriptorMismatch, descriptor.Name, snapshot.Descriptors[index].Identity, identity)
			return nil, closeAfterFailure(duplicates, mismatch)
		}
	}

	return &Adoption{snapshot: snapshot, descriptors: duplicates}, nil
}

// Adoption owns the duplicated descriptors for one successfully validated
// handoff. It must not be copied after first use.
type Adoption struct {
	snapshot    Snapshot
	descriptors *custody.Set
	closeOnce   sync.Once
	closeErr    error
}

// Snapshot returns an independently allocated metadata snapshot.
func (adoption *Adoption) Snapshot() Snapshot {
	if adoption == nil {
		return Snapshot{}
	}
	return cloneSnapshot(adoption.snapshot)
}

// Descriptors returns borrowed descriptor metadata. The numbers remain valid
// only until Adoption.Close begins and callers must not close them.
func (adoption *Adoption) Descriptors() []custody.Descriptor {
	if adoption == nil || adoption.descriptors == nil {
		return nil
	}
	return adoption.descriptors.Descriptors()
}

// Close releases every adopted descriptor exactly once. Concurrent and later
// callers wait for and receive the same close result.
func (adoption *Adoption) Close() error {
	if adoption == nil {
		return nil
	}
	adoption.closeOnce.Do(func() {
		if adoption.descriptors != nil {
			adoption.closeErr = adoption.descriptors.Close()
		}
	})
	return adoption.closeErr
}

type wireSnapshot struct {
	Unit        wireUnitState    `json:"unit"`
	JobCursor   uint64           `json:"job_cursor"`
	Descriptors []wireDescriptor `json:"descriptors"`
	SenderPID   int              `json:"sender_pid"`
}

type wireUnitState struct {
	Name   systemd.UnitName    `json:"name"`
	Load   systemd.LoadState   `json:"load"`
	Active systemd.ActiveState `json:"active"`
	Sub    string              `json:"sub"`
}

type wireDescriptor struct {
	Name   string `json:"name"`
	Number int    `json:"number"`
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

func encodeSnapshot(snapshot Snapshot) wireSnapshot {
	document := wireSnapshot{
		Unit: wireUnitState{
			Name:   snapshot.Unit.Name,
			Load:   snapshot.Unit.Load,
			Active: snapshot.Unit.Active,
			Sub:    snapshot.Unit.Sub,
		},
		JobCursor:   snapshot.JobCursor,
		Descriptors: make([]wireDescriptor, len(snapshot.Descriptors)),
		SenderPID:   snapshot.SenderPID,
	}
	for index, descriptor := range snapshot.Descriptors {
		document.Descriptors[index] = wireDescriptor{
			Name:   descriptor.Name,
			Number: descriptor.Number,
			Device: descriptor.Identity.Device,
			Inode:  descriptor.Identity.Inode,
		}
	}
	return document
}

func decodeSnapshot(data []byte) (Snapshot, error) {
	var document wireSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return Snapshot{}, fmt.Errorf("%w: decode systemd handoff: %w", lifecycle.ErrInvalidArtifact, err)
	}
	if document.Descriptors == nil {
		return Snapshot{}, fmt.Errorf("%w: missing descriptors", lifecycle.ErrInvalidArtifact)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("additional JSON value")
		}
		return Snapshot{}, fmt.Errorf("%w: trailing artifact data: %w", lifecycle.ErrInvalidArtifact, err)
	}

	snapshot := Snapshot{
		Unit: systemd.UnitState{
			Name:   document.Unit.Name,
			Load:   document.Unit.Load,
			Active: document.Unit.Active,
			Sub:    document.Unit.Sub,
		},
		JobCursor:   document.JobCursor,
		Descriptors: make([]DescriptorSnapshot, len(document.Descriptors)),
		SenderPID:   document.SenderPID,
	}
	for index, descriptor := range document.Descriptors {
		snapshot.Descriptors[index] = DescriptorSnapshot{
			Name:   descriptor.Name,
			Number: descriptor.Number,
			Identity: DescriptorIdentity{
				Device: descriptor.Device,
				Inode:  descriptor.Inode,
			},
		}
	}
	return canonicalSnapshot(snapshot), nil
}

func canonicalSnapshot(snapshot Snapshot) Snapshot {
	snapshot = cloneSnapshot(snapshot)
	slices.SortFunc(snapshot.Descriptors, func(left, right DescriptorSnapshot) int {
		if left.Name != right.Name {
			if left.Name < right.Name {
				return -1
			}
			return 1
		}
		if left.Number < right.Number {
			return -1
		}
		if left.Number > right.Number {
			return 1
		}
		return 0
	})
	return snapshot
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Descriptors = slices.Clone(snapshot.Descriptors)
	return snapshot
}

func closeAfterFailure(descriptors *custody.Set, cause error) error {
	return errors.Join(cause, descriptors.Close())
}

func isNilCollaborator(collaborator any) bool {
	if collaborator == nil {
		return true
	}
	value := reflect.ValueOf(collaborator)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

var _ lifecyclehandoff.Exporter[Snapshot] = (*Exporter)(nil)
var _ lifecyclehandoff.Adopter[*Adoption] = (*Adopter)(nil)
