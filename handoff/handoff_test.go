package handoff

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	lifecycle "github.com/justusperillieux/lifecycle"
	lifecyclehandoff "github.com/justusperillieux/lifecycle/handoff"

	systemd "github.com/justusperillieux/systemd"
	"github.com/justusperillieux/systemd/custody"
)

const testMediaType = "application/vnd.justusperillieux.systemd-handoff+json"

var _ lifecyclehandoff.Exporter[Snapshot] = (*Exporter)(nil)
var _ lifecyclehandoff.Adopter[*Adoption] = (*Adopter)(nil)

type stateReaderFunc func(context.Context, systemd.UnitName) (systemd.UnitState, error)

func (function stateReaderFunc) State(ctx context.Context, name systemd.UnitName) (systemd.UnitState, error) {
	return function(ctx, name)
}

type pointerStateReader struct{}

func (*pointerStateReader) State(context.Context, systemd.UnitName) (systemd.UnitState, error) {
	return systemd.UnitState{}, nil
}

type pointerDescriptorOperations struct{}

func (*pointerDescriptorOperations) DuplicateCloexec(int) (int, error) { return 0, nil }
func (*pointerDescriptorOperations) Close(int) error                   { return nil }
func (*pointerDescriptorOperations) Identity(int) (DescriptorIdentity, error) {
	return DescriptorIdentity{}, nil
}

type fakeDescriptorOperations struct {
	mu sync.Mutex

	duplicates       map[int]int
	duplicateErrors  map[int]error
	identities       map[int]DescriptorIdentity
	identityErrors   map[int]error
	closeErrors      map[int]error
	duplicateCalls   []int
	identityCalls    []int
	closeCalls       []int
	closeStarted     chan struct{}
	closeRelease     chan struct{}
	closeStartedOnce sync.Once
}

func (operations *fakeDescriptorOperations) DuplicateCloexec(descriptor int) (int, error) {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	operations.duplicateCalls = append(operations.duplicateCalls, descriptor)
	if err := operations.duplicateErrors[descriptor]; err != nil {
		return 0, err
	}
	return operations.duplicates[descriptor], nil
}

func (operations *fakeDescriptorOperations) Identity(descriptor int) (DescriptorIdentity, error) {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	operations.identityCalls = append(operations.identityCalls, descriptor)
	if err := operations.identityErrors[descriptor]; err != nil {
		return DescriptorIdentity{}, err
	}
	return operations.identities[descriptor], nil
}

func (operations *fakeDescriptorOperations) Close(descriptor int) error {
	operations.mu.Lock()
	operations.closeCalls = append(operations.closeCalls, descriptor)
	started := operations.closeStarted
	release := operations.closeRelease
	err := operations.closeErrors[descriptor]
	operations.mu.Unlock()

	if started != nil {
		operations.closeStartedOnce.Do(func() { close(started) })
	}
	if release != nil {
		<-release
	}
	return err
}

func (operations *fakeDescriptorOperations) calls() (duplicates, identities, closes []int) {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	return slices.Clone(operations.duplicateCalls), slices.Clone(operations.identityCalls), slices.Clone(operations.closeCalls)
}

// FR-SYSD-22
func TestExportProducesCanonicalStateOnlyArtifact(t *testing.T) {
	snapshot := validSnapshot()
	snapshot.Descriptors[0], snapshot.Descriptors[1] = snapshot.Descriptors[1], snapshot.Descriptors[0]
	original := cloneTestSnapshot(snapshot)

	artifact, err := NewExporter().Export(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.MediaType != testMediaType || artifact.Version != 1 {
		t.Fatalf("artifact envelope = (%q, %d), want (%q, 1)", artifact.MediaType, artifact.Version, testMediaType)
	}
	if err := artifact.Validate(); err != nil {
		t.Fatalf("Artifact.Validate() = %v", err)
	}
	want := `{"unit":{"name":"demo.service","load":"loaded","active":"active","sub":"running"},"job_cursor":17,"descriptors":[{"name":"http","number":3,"device":8,"inode":101},{"name":"metrics","number":4,"device":8,"inode":102}],"sender_pid":123}`
	if string(artifact.Data) != want {
		t.Fatalf("artifact data = %s\nwant          = %s", artifact.Data, want)
	}
	if !reflect.DeepEqual(snapshot, original) {
		t.Fatalf("Export mutated snapshot:\n got %#v\nwant %#v", snapshot, original)
	}

	canonical, err := NewExporter().Export(context.Background(), validSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if artifact.ID != canonical.ID || artifact.Digest != canonical.Digest || !bytes.Equal(artifact.Data, canonical.Data) {
		t.Fatal("descriptor input order changed canonical artifact identity")
	}
}

// FR-SYSD-22
func TestExportRejectsInvalidSnapshotsAndCanceledContexts(t *testing.T) {
	exporter := NewExporter()
	for name, mutate := range map[string]func(*Snapshot){
		"unit state": func(snapshot *Snapshot) { snapshot.Unit.Sub = "" },
		"sender PID": func(snapshot *Snapshot) { snapshot.SenderPID = 0 },
		"descriptor": func(snapshot *Snapshot) { snapshot.Descriptors[1].Number = snapshot.Descriptors[0].Number },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := validSnapshot()
			mutate(&snapshot)
			_, err := exporter.Export(context.Background(), snapshot)
			if !errors.Is(err, lifecycle.ErrInvalidArtifact) || !errors.Is(err, ErrInvalidSnapshot) {
				t.Fatalf("Export() error = %v, want ErrInvalidArtifact and ErrInvalidSnapshot", err)
			}
		})
	}

	wantErr := errors.New("export canceled")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(wantErr)
	if _, err := exporter.Export(ctx, validSnapshot()); !errors.Is(err, wantErr) {
		t.Fatalf("Export() error = %v, want context cause", err)
	}
}

// FR-SYSD-23, NFR-SYSD-06
func TestAdoptValidatesLiveStateAndOwnsIndependentDescriptors(t *testing.T) {
	snapshot := validSnapshot()
	artifact := mustExport(t, snapshot)
	operations := validOperations()
	stateCalls := 0
	adopter := mustAdopter(t, stateReaderFunc(func(_ context.Context, name systemd.UnitName) (systemd.UnitState, error) {
		stateCalls++
		if name != snapshot.Unit.Name {
			t.Fatalf("State name = %q, want %q", name, snapshot.Unit.Name)
		}
		return snapshot.Unit, nil
	}), operations)

	adoption, err := adopter.Adopt(context.Background(), artifact)
	if err != nil {
		t.Fatal(err)
	}
	if stateCalls != 1 {
		t.Fatalf("State calls = %d, want 1", stateCalls)
	}
	if got := adoption.Snapshot(); !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("Snapshot() = %#v, want %#v", got, snapshot)
	}
	wantDescriptors := []custody.Descriptor{{Name: "http", Number: 103}, {Name: "metrics", Number: 104}}
	if got := adoption.Descriptors(); !reflect.DeepEqual(got, wantDescriptors) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, wantDescriptors)
	}

	copyOfSnapshot := adoption.Snapshot()
	copyOfSnapshot.Descriptors[0].Name = "changed"
	copyOfDescriptors := adoption.Descriptors()
	copyOfDescriptors[0].Name = "changed"
	if adoption.Snapshot().Descriptors[0].Name != "http" || adoption.Descriptors()[0].Name != "http" {
		t.Fatal("Adoption accessors exposed mutable internal slices")
	}

	duplicates, identities, _ := operations.calls()
	if !slices.Equal(duplicates, []int{3, 4}) || !slices.Equal(identities, []int{103, 104}) {
		t.Fatalf("descriptor calls = duplicate %v identity %v", duplicates, identities)
	}
	if err := adoption.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, closes := operations.calls(); !slices.Equal(closes, []int{103, 104}) {
		t.Fatalf("Close calls = %v, want [103 104]", closes)
	}
}

// FR-SYSD-23, NFR-SYSD-06
func TestAdoptRejectsInvalidEnvelopeBeforeSideEffects(t *testing.T) {
	snapshot := validSnapshot()
	valid := mustExport(t, snapshot)

	for name, artifact := range map[string]lifecyclehandoff.Artifact{
		"integrity": func() lifecyclehandoff.Artifact {
			tampered := valid.Clone()
			tampered.Data[0]++
			return tampered
		}(),
		"media type": mustArtifact(t, "application/other", 1, valid.Data),
		"version":    mustArtifact(t, testMediaType, 99, valid.Data),
		"unknown field": mustArtifact(t, testMediaType, 1,
			append(bytes.TrimSuffix(valid.Data, []byte("}")), []byte(`,"resource_claims":["secret"]}`)...)),
		"trailing data": mustArtifact(t, testMediaType, 1, append(slices.Clone(valid.Data), []byte("\n{}")...)),
	} {
		t.Run(name, func(t *testing.T) {
			operations := validOperations()
			stateCalls := 0
			adopter := mustAdopter(t, stateReaderFunc(func(context.Context, systemd.UnitName) (systemd.UnitState, error) {
				stateCalls++
				return snapshot.Unit, nil
			}), operations)
			_, err := adopter.Adopt(context.Background(), artifact)
			switch name {
			case "integrity":
				if !errors.Is(err, lifecycle.ErrIntegrity) {
					t.Fatalf("Adopt() error = %v, want ErrIntegrity", err)
				}
			case "version":
				if !errors.Is(err, ErrUnsupportedVersion) {
					t.Fatalf("Adopt() error = %v, want ErrUnsupportedVersion", err)
				}
			default:
				if !errors.Is(err, lifecycle.ErrInvalidArtifact) {
					t.Fatalf("Adopt() error = %v, want ErrInvalidArtifact", err)
				}
			}
			duplicates, identities, closes := operations.calls()
			if stateCalls != 0 || len(duplicates)+len(identities)+len(closes) != 0 {
				t.Fatalf("invalid artifact caused side effects: state=%d duplicate=%v identity=%v close=%v", stateCalls, duplicates, identities, closes)
			}
		})
	}
}

// FR-SYSD-23, NFR-SYSD-06
func TestAdoptRejectsLiveUnitAndDescriptorMismatches(t *testing.T) {
	snapshot := validSnapshot()
	artifact := mustExport(t, snapshot)

	t.Run("unit state", func(t *testing.T) {
		operations := validOperations()
		live := snapshot.Unit
		live.Active = systemd.ActiveStateFailed
		adopter := mustAdopter(t, stateReaderFunc(func(context.Context, systemd.UnitName) (systemd.UnitState, error) {
			return live, nil
		}), operations)
		if adoption, err := adopter.Adopt(context.Background(), artifact); adoption != nil || !errors.Is(err, ErrUnitStateMismatch) {
			t.Fatalf("Adopt() = (%#v, %v), want nil ErrUnitStateMismatch", adoption, err)
		}
		duplicates, _, closes := operations.calls()
		if len(duplicates)+len(closes) != 0 {
			t.Fatalf("unit mismatch touched descriptors: duplicate=%v close=%v", duplicates, closes)
		}
	})

	t.Run("descriptor identity", func(t *testing.T) {
		operations := validOperations()
		operations.identities[104] = DescriptorIdentity{Device: 8, Inode: 999}
		closeErr := errors.New("cleanup failed")
		operations.closeErrors = map[int]error{103: closeErr}
		adopter := mustAdopter(t, matchingStateReader(snapshot.Unit), operations)
		adoption, err := adopter.Adopt(context.Background(), artifact)
		if adoption != nil || !errors.Is(err, ErrDescriptorMismatch) || !errors.Is(err, closeErr) {
			t.Fatalf("Adopt() = (%#v, %v), want descriptor mismatch plus cleanup error", adoption, err)
		}
		_, identities, closes := operations.calls()
		if !slices.Equal(identities, []int{103, 104}) || !slices.Equal(closes, []int{103, 104}) {
			t.Fatalf("failure calls = identity %v close %v, want all duplicates closed", identities, closes)
		}
	})

	t.Run("descriptor inspection", func(t *testing.T) {
		operations := validOperations()
		identityErr := errors.New("fstat failed")
		operations.identityErrors = map[int]error{103: identityErr}
		adopter := mustAdopter(t, matchingStateReader(snapshot.Unit), operations)
		adoption, err := adopter.Adopt(context.Background(), artifact)
		if adoption != nil || !errors.Is(err, identityErr) {
			t.Fatalf("Adopt() = (%#v, %v), want identity error", adoption, err)
		}
		if _, _, closes := operations.calls(); !slices.Equal(closes, []int{103, 104}) {
			t.Fatalf("Close calls = %v, want all duplicates closed", closes)
		}
	})
}

// FR-SYSD-23, NFR-SYSD-06
func TestAdoptHonorsCancellationAndCleansDuplicates(t *testing.T) {
	snapshot := validSnapshot()
	artifact := mustExport(t, snapshot)
	wantErr := errors.New("adoption canceled")

	t.Run("before validation", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(wantErr)
		operations := validOperations()
		stateCalls := 0
		adopter := mustAdopter(t, stateReaderFunc(func(context.Context, systemd.UnitName) (systemd.UnitState, error) {
			stateCalls++
			return snapshot.Unit, nil
		}), operations)
		if _, err := adopter.Adopt(ctx, artifact); !errors.Is(err, wantErr) {
			t.Fatalf("Adopt() error = %v, want context cause", err)
		}
		duplicates, identities, closes := operations.calls()
		if stateCalls != 0 || len(duplicates)+len(identities)+len(closes) != 0 {
			t.Fatalf("canceled adoption caused side effects: state=%d duplicate=%v identity=%v close=%v", stateCalls, duplicates, identities, closes)
		}
	})

	t.Run("after state read", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		operations := validOperations()
		adopter := mustAdopter(t, stateReaderFunc(func(context.Context, systemd.UnitName) (systemd.UnitState, error) {
			cancel(wantErr)
			return snapshot.Unit, nil
		}), operations)
		if _, err := adopter.Adopt(ctx, artifact); !errors.Is(err, wantErr) {
			t.Fatalf("Adopt() error = %v, want context cause", err)
		}
		duplicates, identities, closes := operations.calls()
		if len(duplicates)+len(identities)+len(closes) != 0 {
			t.Fatalf("post-state cancellation touched descriptors: duplicate=%v identity=%v close=%v", duplicates, identities, closes)
		}
	})
}

// FR-SYSD-23, NFR-SYSD-06
func TestAdoptionCloseIsConcurrentIdempotentAndSharesResult(t *testing.T) {
	snapshot := validSnapshot()
	closeErr := errors.New("close failed")
	operations := validOperations()
	operations.closeErrors = map[int]error{103: closeErr}
	operations.closeStarted = make(chan struct{})
	operations.closeRelease = make(chan struct{})
	adopter := mustAdopter(t, matchingStateReader(snapshot.Unit), operations)
	adoption, err := adopter.Adopt(context.Background(), mustExport(t, snapshot))
	if err != nil {
		t.Fatal(err)
	}

	const callers = 8
	results := make(chan error, callers)
	for range callers {
		go func() { results <- adoption.Close() }()
	}
	<-operations.closeStarted
	select {
	case err := <-results:
		t.Fatalf("concurrent Close returned before descriptor close completed: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(operations.closeRelease)
	for range callers {
		if err := <-results; !errors.Is(err, closeErr) {
			t.Fatalf("Close() error = %v, want shared close error", err)
		}
	}
	if err := adoption.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("repeated Close() error = %v, want shared close error", err)
	}
	if _, _, closes := operations.calls(); !slices.Equal(closes, []int{103, 104}) {
		t.Fatalf("Close calls = %v, want one close per descriptor", closes)
	}
}

// FR-SYSD-23, NFR-SYSD-06
func TestNewAdopterRejectsNilCollaborators(t *testing.T) {
	validReader := matchingStateReader(validSnapshot().Unit)
	validOperations := validOperations()
	var nilReader StateReader
	var typedNilReader *pointerStateReader
	var nilOperations DescriptorOperations
	var typedNilOperations *pointerDescriptorOperations

	for name, values := range map[string]struct {
		reader     StateReader
		operations DescriptorOperations
	}{
		"nil reader":           {reader: nilReader, operations: validOperations},
		"typed nil reader":     {reader: typedNilReader, operations: validOperations},
		"nil operations":       {reader: validReader, operations: nilOperations},
		"typed nil operations": {reader: validReader, operations: typedNilOperations},
	} {
		t.Run(name, func(t *testing.T) {
			adopter, err := NewAdopter(values.reader, values.operations)
			if adopter != nil || !errors.Is(err, ErrInvalidAdopter) {
				t.Fatalf("NewAdopter() = (%#v, %v), want nil ErrInvalidAdopter", adopter, err)
			}
		})
	}
}

func validSnapshot() Snapshot {
	return Snapshot{
		Unit: systemd.UnitState{
			Name:   "demo.service",
			Load:   systemd.LoadStateLoaded,
			Active: systemd.ActiveStateActive,
			Sub:    "running",
		},
		JobCursor: 17,
		Descriptors: []DescriptorSnapshot{
			{Name: "http", Number: 3, Identity: DescriptorIdentity{Device: 8, Inode: 101}},
			{Name: "metrics", Number: 4, Identity: DescriptorIdentity{Device: 8, Inode: 102}},
		},
		SenderPID: 123,
	}
}

func cloneTestSnapshot(snapshot Snapshot) Snapshot {
	snapshot.Descriptors = slices.Clone(snapshot.Descriptors)
	return snapshot
}

func validOperations() *fakeDescriptorOperations {
	return &fakeDescriptorOperations{
		duplicates: map[int]int{3: 103, 4: 104},
		identities: map[int]DescriptorIdentity{
			103: {Device: 8, Inode: 101},
			104: {Device: 8, Inode: 102},
		},
	}
}

func matchingStateReader(state systemd.UnitState) StateReader {
	return stateReaderFunc(func(context.Context, systemd.UnitName) (systemd.UnitState, error) {
		return state, nil
	})
}

func mustAdopter(t *testing.T, reader StateReader, operations DescriptorOperations) *Adopter {
	t.Helper()
	adopter, err := NewAdopter(reader, operations)
	if err != nil {
		t.Fatal(err)
	}
	return adopter
}

func mustExport(t *testing.T, snapshot Snapshot) lifecyclehandoff.Artifact {
	t.Helper()
	artifact, err := NewExporter().Export(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}

func mustArtifact(t *testing.T, mediaType string, version uint64, data []byte) lifecyclehandoff.Artifact {
	t.Helper()
	artifact, err := lifecyclehandoff.NewArtifact(mediaType, version, slices.Clone(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	return artifact
}
