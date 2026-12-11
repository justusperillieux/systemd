package custody

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

// FR-SYSD-19, NFR-SYSD-06
func TestAdoptTakesOwnershipOnlyAfterValidation(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(nil)
	descriptors := []Descriptor{{Name: "api", Number: 10}, {Name: "metrics", Number: 11}}
	set, err := Adopt(operations, descriptors)
	if err != nil {
		t.Fatal(err)
	}
	descriptors[0].Number = 99
	got := set.Descriptors()
	if want := []Descriptor{{Name: "api", Number: 10}, {Name: "metrics", Number: 11}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, want)
	}
	got[0].Number = 98
	if set.Descriptors()[0].Number != 10 {
		t.Fatal("Descriptors() exposed mutable internal state")
	}

	if err := set.Close(); err != nil {
		t.Fatal(err)
	}
	if err := set.Close(); err != nil {
		t.Fatalf("second Close() = %v", err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{10, 11}) {
		t.Fatalf("closed descriptors = %v, want [10 11]", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestAdoptRejectsInvalidDescriptorsWithoutTakingOwnership(t *testing.T) {
	t.Parallel()

	longName := make([]byte, MaxDescriptorNameBytes+1)
	for index := range longName {
		longName[index] = 'a'
	}
	tests := []Descriptor{
		{Name: "has:colon", Number: 3},
		{Name: "has\nnewline", Number: 3},
		{Name: string([]byte{'a', 0x7f}), Number: 3},
		{Name: string(longName), Number: 3},
		{Name: "valid", Number: -1},
	}
	for _, descriptor := range tests {
		descriptor := descriptor
		t.Run(descriptor.Name, func(t *testing.T) {
			t.Parallel()
			operations := newFakeOperations(nil)
			if _, err := Adopt(operations, []Descriptor{descriptor}); !errors.Is(err, ErrInvalidDescriptor) {
				t.Fatalf("Adopt() = %v, want ErrInvalidDescriptor", err)
			}
			if got := operations.closedDescriptors(); len(got) != 0 {
				t.Fatalf("closed descriptors = %v, want none", got)
			}
		})
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestAdoptAcceptsEmptyDescriptorName(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(nil)
	set, err := Adopt(operations, []Descriptor{{Name: "", Number: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Close(); err != nil {
		t.Fatal(err)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestDuplicateCreatesCloexecOwnedCopies(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(map[int]int{3: 30, 4: 40})
	sources := []Descriptor{{Name: "api", Number: 3}, {Name: "metrics", Number: 4}}
	set, err := Duplicate(operations, sources)
	if err != nil {
		t.Fatal(err)
	}
	if got := operations.duplicatedDescriptors(); !reflect.DeepEqual(got, []int{3, 4}) {
		t.Fatalf("DuplicateCloexec calls = %v, want [3 4]", got)
	}
	want := []Descriptor{{Name: "api", Number: 30}, {Name: "metrics", Number: 40}}
	if got := set.Descriptors(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptors() = %#v, want %#v", got, want)
	}
	if err := set.Close(); err != nil {
		t.Fatal(err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30, 40}) {
		t.Fatalf("closed descriptors = %v, want duplicate ownership only", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestSetDuplicateCreatesIndependentCustody(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(map[int]int{10: 20})
	original, err := Adopt(operations, []Descriptor{{Name: "api", Number: 10}})
	if err != nil {
		t.Fatal(err)
	}
	clone, err := original.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	if got := clone.Descriptors(); !reflect.DeepEqual(got, []Descriptor{{Name: "api", Number: 20}}) {
		t.Fatalf("clone descriptors = %#v", got)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	if got := clone.Descriptors(); !reflect.DeepEqual(got, []Descriptor{{Name: "api", Number: 20}}) {
		t.Fatalf("clone changed after original close: %#v", got)
	}
	if err := clone.Close(); err != nil {
		t.Fatal(err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{10, 20}) {
		t.Fatalf("closed descriptors = %v, want [10 20]", got)
	}
	if _, err := original.Duplicate(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Duplicate() after Close = %v, want ErrClosed", err)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestDuplicateCleansUpPartialCopiesOnFailure(t *testing.T) {
	t.Parallel()

	want := errors.New("dup failed")
	operations := newFakeOperations(map[int]int{3: 30})
	operations.duplicateErr[4] = want
	_, err := Duplicate(operations, []Descriptor{{Name: "first", Number: 3}, {Name: "second", Number: 4}})
	if !errors.Is(err, want) {
		t.Fatalf("Duplicate() = %v, want %v", err, want)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30}) {
		t.Fatalf("cleanup closed descriptors = %v, want [30]", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestDuplicateJoinsPartialCleanupFailure(t *testing.T) {
	t.Parallel()

	duplicateFailure := errors.New("dup failed")
	closeFailure := errors.New("close failed")
	operations := newFakeOperations(map[int]int{3: 30})
	operations.duplicateErr[4] = duplicateFailure
	operations.closeErr[30] = closeFailure
	_, err := Duplicate(operations, []Descriptor{{Name: "first", Number: 3}, {Name: "second", Number: 4}})
	if !errors.Is(err, duplicateFailure) || !errors.Is(err, closeFailure) {
		t.Fatalf("Duplicate() = %v, want joined duplicate and cleanup failures", err)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestDuplicateClosesRepeatedResultOnlyOnce(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(map[int]int{3: 30, 4: 30})
	_, err := Duplicate(operations, []Descriptor{{Name: "first", Number: 3}, {Name: "second", Number: 4}})
	if !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("Duplicate() = %v, want ErrInvalidDescriptor", err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{30}) {
		t.Fatalf("cleanup closed descriptors = %v, want [30] exactly once", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestDuplicateNeverTakesOwnershipOfAReportedSourceDescriptor(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(map[int]int{3: 3})
	_, err := Duplicate(operations, []Descriptor{{Name: "source", Number: 3}})
	if !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("Duplicate() = %v, want ErrInvalidDescriptor", err)
	}
	if got := operations.closedDescriptors(); len(got) != 0 {
		t.Fatalf("cleanup closed source descriptors = %v, want none", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestCloseAttemptsEveryDescriptorAndJoinsFailures(t *testing.T) {
	t.Parallel()

	first := errors.New("first close failed")
	second := errors.New("second close failed")
	operations := newFakeOperations(nil)
	operations.closeErr[10] = first
	operations.closeErr[12] = second
	set, err := Adopt(operations, []Descriptor{
		{Name: "first", Number: 10},
		{Name: "middle", Number: 11},
		{Name: "last", Number: 12},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = set.Close()
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("Close() = %v, want both close failures", err)
	}
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{10, 11, 12}) {
		t.Fatalf("closed descriptors = %v, want all descriptors", got)
	}
	if err := set.Close(); err != nil {
		t.Fatalf("second Close() = %v, want nil", err)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestSetCloseIsSafeUnderConcurrency(t *testing.T) {
	t.Parallel()

	operations := newFakeOperations(nil)
	set, err := Adopt(operations, []Descriptor{{Name: "api", Number: 10}})
	if err != nil {
		t.Fatal(err)
	}
	const closers = 32
	var wait sync.WaitGroup
	wait.Add(closers)
	for index := 0; index < closers; index++ {
		go func() {
			defer wait.Done()
			if err := set.Close(); err != nil {
				t.Errorf("Close() = %v", err)
			}
		}()
	}
	wait.Wait()
	if got := operations.closedDescriptors(); !reflect.DeepEqual(got, []int{10}) {
		t.Fatalf("closed descriptors = %v, want [10]", got)
	}
}

// FR-SYSD-19, NFR-SYSD-06
func TestCustodyRequiresDescriptorOperations(t *testing.T) {
	t.Parallel()

	if _, err := Adopt(nil, nil); !errors.Is(err, ErrInvalidOperations) {
		t.Fatalf("Adopt(nil) = %v, want ErrInvalidOperations", err)
	}
	if _, err := Duplicate(nil, nil); !errors.Is(err, ErrInvalidOperations) {
		t.Fatalf("Duplicate(nil) = %v, want ErrInvalidOperations", err)
	}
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
