package activation

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/justusperillieux/systemd/custody"
)

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentDuplicatesMatchingNamedDescriptorsBeforeTransfer(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDS":     "2",
		"LISTEN_FDNAMES": "api:metrics",
	})
	operations := newFakeOperations(map[int]int{FirstDescriptor: 30, FirstDescriptor + 1: 40})
	listeners, err := FromEnvironment(environment, 4711, operations)
	if err != nil {
		t.Fatal(err)
	}
	if got := operations.duplicatedDescriptors(); !reflect.DeepEqual(got, []int{3, 4}) {
		t.Fatalf("DuplicateCloexec calls = %v, want [3 4]", got)
	}
	want := []custody.Descriptor{{Name: "api", Number: 30}, {Name: "metrics", Number: 40}}
	if got := listeners.Descriptors(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, want)
	}
	if got := listeners.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}
	if err := listeners.Close(); err != nil {
		t.Fatal(err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30, 40}) {
		t.Fatalf("closed descriptors = %v, want duplicate ownership only", got)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentUsesUnknownForMissingNames(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID": "4711",
		"LISTEN_FDS": "2",
	})
	operations := newFakeOperations(map[int]int{3: 30, 4: 40})
	listeners, err := FromEnvironment(environment, 4711, operations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	want := []custody.Descriptor{{Name: UnknownName, Number: 30}, {Name: UnknownName, Number: 40}}
	if got := listeners.Descriptors(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, want)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentIgnoresVariablesForAnotherProcess(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4712",
		"LISTEN_FDS":     "not-a-number",
		"LISTEN_FDNAMES": "bad::names",
	})
	operations := newFakeOperations(nil)
	listeners, err := FromEnvironment(environment, 4711, operations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	if listeners.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", listeners.Len())
	}
	if got := operations.duplicatedDescriptors(); len(got) != 0 {
		t.Fatalf("duplicated descriptors = %v, want none", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentWithoutListenPIDReturnsEmptyAndScrubs(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_FDS":     "2",
		"LISTEN_FDNAMES": "api:metrics",
	})
	listeners, err := FromEnvironment(environment, 4711, newFakeOperations(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	if listeners.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", listeners.Len())
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentMatchingPIDWithoutFDsReturnsEmpty(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"LISTEN_PID": "4711"})
	listeners, err := FromEnvironment(environment, 4711, newFakeOperations(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	if listeners.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", listeners.Len())
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentIgnoresNamesWithoutDescriptors(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDNAMES": "api",
	})
	operations := newFakeOperations(nil)
	listeners, err := FromEnvironment(environment, 4711, operations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	if listeners.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", listeners.Len())
	}
	if got := operations.duplicatedDescriptors(); len(got) != 0 {
		t.Fatalf("duplicated descriptors = %v, want none", got)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentAcceptsEmptyDescriptorNames(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDS":     "2",
		"LISTEN_FDNAMES": "api:",
	})
	listeners, err := FromEnvironment(environment, 4711, newFakeOperations(map[int]int{3: 30, 4: 40}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listeners.Close() })
	want := []custody.Descriptor{{Name: "api", Number: 30}, {Name: "", Number: 40}}
	if got := listeners.Descriptors(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, want)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentWithIdentityValidatesPIDFDID(t *testing.T) {
	t.Parallel()

	currentID := uint64(9001)
	identity := ProcessIdentity{ProcessID: 4711, PIDFDID: &currentID}
	tests := []struct {
		name          string
		pidfdID       string
		wantLength    int
		wantErr       error
		wantDuplicate bool
	}{
		{name: "matching", pidfdID: "9001", wantLength: 1, wantDuplicate: true},
		{name: "mismatched", pidfdID: "9002"},
		{name: "malformed", pidfdID: "not-an-inode", wantErr: ErrInvalidEnvironment},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			environment := newFakeEnvironment(map[string]string{
				"LISTEN_PID":     "4711",
				"LISTEN_PIDFDID": test.pidfdID,
				"LISTEN_FDS":     "1",
				"LISTEN_FDNAMES": "api",
			})
			operations := newFakeOperations(map[int]int{3: 30})
			listeners, err := FromEnvironmentWithIdentity(environment, identity, operations)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("FromEnvironmentWithIdentity() = %v, want %v", err, test.wantErr)
			}
			if listeners != nil {
				t.Cleanup(func() { _ = listeners.Close() })
				if listeners.Len() != test.wantLength {
					t.Fatalf("Len() = %d, want %d", listeners.Len(), test.wantLength)
				}
			}
			wantCalls := 0
			if test.wantDuplicate {
				wantCalls = 1
			}
			if got := len(operations.duplicatedDescriptors()); got != wantCalls {
				t.Fatalf("duplicate calls = %d, want %d", got, wantCalls)
			}
			if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
				t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
			}
		})
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentStrictlyValidatesPIDCountAndNames(t *testing.T) {
	t.Parallel()

	tooLongName := strings.Repeat("a", custody.MaxDescriptorNameBytes+1)
	tests := []struct {
		name   string
		values map[string]string
	}{
		{name: "invalid pid", values: map[string]string{"LISTEN_PID": "invalid", "LISTEN_FDS": "1"}},
		{name: "zero pid", values: map[string]string{"LISTEN_PID": "0", "LISTEN_FDS": "1"}},
		{name: "empty count", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": ""}},
		{name: "zero count", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "0"}},
		{name: "negative count", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "-1"}},
		{name: "invalid count", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "invalid"}},
		{name: "overflow count", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "2147483645"}},
		{name: "too few names", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "2", "LISTEN_FDNAMES": "api"}},
		{name: "too many names", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "1", "LISTEN_FDNAMES": "api:metrics"}},
		{name: "control in name", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "1", "LISTEN_FDNAMES": "bad\nname"}},
		{name: "long name", values: map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "1", "LISTEN_FDNAMES": tooLongName}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			environment := newFakeEnvironment(test.values)
			operations := newFakeOperations(nil)
			if _, err := FromEnvironment(environment, 4711, operations); !errors.Is(err, ErrInvalidEnvironment) {
				t.Fatalf("FromEnvironment() = %v, want ErrInvalidEnvironment", err)
			}
			if got := operations.duplicatedDescriptors(); len(got) != 0 {
				t.Fatalf("duplicated descriptors = %v, want none", got)
			}
			if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
				t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
			}
		})
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentCleansUpPartialDuplicates(t *testing.T) {
	t.Parallel()

	want := errors.New("dup failed")
	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDS":     "2",
		"LISTEN_FDNAMES": "api:metrics",
	})
	operations := newFakeOperations(map[int]int{3: 30})
	operations.duplicateErr[4] = want
	if _, err := FromEnvironment(environment, 4711, operations); !errors.Is(err, want) {
		t.Fatalf("FromEnvironment() = %v, want %v", err, want)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30}) {
		t.Fatalf("cleanup closed descriptors = %v, want [30]", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentCleansUpDuplicatesWhenScrubbingFails(t *testing.T) {
	t.Parallel()

	want := errors.New("unset failed")
	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDS":     "1",
		"LISTEN_FDNAMES": "api",
	})
	environment.unsetErr["LISTEN_FDS"] = want
	operations := newFakeOperations(map[int]int{3: 30})
	if _, err := FromEnvironment(environment, 4711, operations); !errors.Is(err, want) {
		t.Fatalf("FromEnvironment() = %v, want %v", err, want)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30}) {
		t.Fatalf("cleanup closed descriptors = %v, want [30]", got)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want all keys attempted", got)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestListenersDuplicateCreatesIndependentOwnership(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{
		"LISTEN_PID":     "4711",
		"LISTEN_FDS":     "1",
		"LISTEN_FDNAMES": "api",
	})
	operations := newFakeOperations(map[int]int{3: 30, 30: 300})
	listeners, err := FromEnvironment(environment, 4711, operations)
	if err != nil {
		t.Fatal(err)
	}
	clone, err := listeners.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	if got := clone.Descriptors(); !reflect.DeepEqual(got, []custody.Descriptor{{Name: "api", Number: 300}}) {
		t.Fatalf("clone descriptors = %#v", got)
	}
	if err := listeners.Close(); err != nil {
		t.Fatal(err)
	}
	if err := clone.Close(); err != nil {
		t.Fatal(err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30, 300}) {
		t.Fatalf("closed descriptors = %v, want independent sets", got)
	}
}

// FR-SYSD-20, NFR-SYSD-05
func TestFromEnvironmentRejectsInvalidDependenciesAndScrubs(t *testing.T) {
	t.Parallel()

	environment := newFakeEnvironment(map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "1"})
	if _, err := FromEnvironment(environment, 0, newFakeOperations(nil)); !errors.Is(err, ErrInvalidProcessID) {
		t.Fatalf("FromEnvironment(pid=0) = %v, want ErrInvalidProcessID", err)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}

	environment = newFakeEnvironment(map[string]string{"LISTEN_PID": "4711", "LISTEN_FDS": "1"})
	if _, err := FromEnvironment(environment, 4711, nil); !errors.Is(err, ErrInvalidOperations) {
		t.Fatalf("FromEnvironment(nil operations) = %v, want ErrInvalidOperations", err)
	}
	if got := environment.unsetKeys(); !reflect.DeepEqual(got, listenEnvironmentKeys) {
		t.Fatalf("unset keys = %q, want %q", got, listenEnvironmentKeys)
	}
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

type fakeOperations struct {
	mu             sync.Mutex
	duplicates     map[int]int
	duplicateErr   map[int]error
	closeErr       map[int]error
	duplicateCalls []int
	closeCalls     []int
}

func newFakeOperations(duplicates map[int]int) *fakeOperations {
	clone := make(map[int]int, len(duplicates))
	for source, duplicate := range duplicates {
		clone[source] = duplicate
	}
	return &fakeOperations{
		duplicates:   clone,
		duplicateErr: make(map[int]error),
		closeErr:     make(map[int]error),
	}
}

func (operations *fakeOperations) DuplicateCloexec(descriptor int) (int, error) {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	operations.duplicateCalls = append(operations.duplicateCalls, descriptor)
	if err := operations.duplicateErr[descriptor]; err != nil {
		return -1, err
	}
	duplicate, exists := operations.duplicates[descriptor]
	if !exists {
		return descriptor + 100, nil
	}
	return duplicate, nil
}

func (operations *fakeOperations) Close(descriptor int) error {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	operations.closeCalls = append(operations.closeCalls, descriptor)
	return operations.closeErr[descriptor]
}

func (operations *fakeOperations) duplicatedDescriptors() []int {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	return append([]int(nil), operations.duplicateCalls...)
}

func (operations *fakeOperations) closedDescriptors() []int {
	operations.mu.Lock()
	defer operations.mu.Unlock()
	return append([]int(nil), operations.closeCalls...)
}

// FR-SYSD-20, NFR-SYSD-05
func TestListenEnvironmentKeysRemainStable(t *testing.T) {
	t.Parallel()
	want := []string{"LISTEN_PID", "LISTEN_PIDFDID", "LISTEN_FDS", "LISTEN_FDNAMES"}
	if !reflect.DeepEqual(listenEnvironmentKeys, want) {
		t.Fatalf("listenEnvironmentKeys = %q, want %q", listenEnvironmentKeys, want)
	}
}
