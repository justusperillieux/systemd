package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	systemd "github.com/justusperillieux/systemd"
)

type managerReaderFunc func(context.Context, systemd.UnitName) (ManagerSnapshot, error)

func (function managerReaderFunc) Diagnostics(ctx context.Context, name systemd.UnitName) (ManagerSnapshot, error) {
	return function(ctx, name)
}

type journalReaderFunc func(context.Context, systemd.UnitName, int) ([]JournalLine, error)

func (function journalReaderFunc) Lines(ctx context.Context, name systemd.UnitName, limit int) ([]JournalLine, error) {
	return function(ctx, name, limit)
}

type pointerManagerReader struct{}

func (*pointerManagerReader) Diagnostics(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
	return ManagerSnapshot{}, nil
}

type pointerJournalReader struct{}

func (*pointerJournalReader) Lines(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
	return nil, nil
}

// FR-SYSD-24, NFR-SYSD-05
func TestCollectProducesSafeCanonicalRedactedPack(t *testing.T) {
	zone := time.FixedZone("source", 2*60*60)
	observation := validManagerSnapshot()
	observation.Timestamps = Timestamps{
		ActiveEnteredAt:   time.Date(2026, time.July, 17, 12, 0, 0, 123, zone),
		ActiveExitedAt:    time.Date(2026, time.July, 17, 12, 30, 0, 456, zone),
		InactiveEnteredAt: time.Date(2026, time.July, 17, 12, 31, 0, 789, zone),
	}
	observation.Properties = []Property{
		{Name: PropertyUser, Value: "worker"},
		{Name: PropertyDescription, Value: "demo password=hunter2"},
		{Name: PropertyRestartPolicy, Value: "on-failure"},
	}
	observation.DescriptorNames = []string{"metrics", "http"}
	original := cloneManagerSnapshot(observation)
	journalInput := []JournalLine{
		{Timestamp: time.Date(2026, time.July, 17, 12, 1, 0, 0, zone), Message: "request token=secret-token accepted"},
		{Timestamp: time.Time{}, Message: "Authorization: Bearer abc.def.ghi"},
	}
	journalOriginal := slices.Clone(journalInput)
	journalLimit := 0

	adapter := mustAdapter(t,
		managerReaderFunc(func(_ context.Context, name systemd.UnitName) (ManagerSnapshot, error) {
			if name != "demo.service" {
				t.Fatalf("manager name = %q, want demo.service", name)
			}
			return observation, nil
		}),
		journalReaderFunc(func(_ context.Context, name systemd.UnitName, limit int) ([]JournalLine, error) {
			if name != "demo.service" {
				t.Fatalf("journal name = %q, want demo.service", name)
			}
			journalLimit = limit
			return journalInput, nil
		}),
	)

	pack, err := adapter.Collect(context.Background(), "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	if !pack.ManagerReachable || pack.Unit != "demo.service" || pack.Load != systemd.LoadStateLoaded || pack.Active != systemd.ActiveStateActive || pack.Sub != "running" {
		t.Fatalf("unit state pack = %#v", pack)
	}
	if pack.Result != "success" || pack.RestartCount != 2 {
		t.Fatalf("result/restart pack = (%q, %d)", pack.Result, pack.RestartCount)
	}
	if !pack.Redacted || pack.Truncated {
		t.Fatalf("redaction flags = redacted %t truncated %t", pack.Redacted, pack.Truncated)
	}
	if journalLimit != MaxJournalLines+1 {
		t.Fatalf("journal limit = %d, want %d", journalLimit, MaxJournalLines+1)
	}
	wantProperties := []Property{
		{Name: PropertyDescription, Value: "demo password=[REDACTED]"},
		{Name: PropertyRestartPolicy, Value: "on-failure"},
		{Name: PropertyUser, Value: "worker"},
	}
	if !reflect.DeepEqual(pack.Properties, wantProperties) {
		t.Fatalf("properties = %#v, want %#v", pack.Properties, wantProperties)
	}
	if !slices.Equal(pack.DescriptorNames, []string{"http", "metrics"}) {
		t.Fatalf("descriptor names = %v", pack.DescriptorNames)
	}
	if len(pack.Journal) != 2 || pack.Journal[0].Message != "request token=[REDACTED] accepted" || pack.Journal[1].Message != "Authorization: [REDACTED]" {
		t.Fatalf("journal = %#v", pack.Journal)
	}
	if pack.Journal[0].Timestamp.Location() != time.UTC || !pack.Journal[1].Timestamp.IsZero() {
		t.Fatalf("journal timestamps = %#v", pack.Journal)
	}
	if pack.Timestamps.ActiveEnteredAt.Location() != time.UTC || !pack.Timestamps.ActiveEnteredAt.Equal(observation.Timestamps.ActiveEnteredAt) {
		t.Fatalf("timestamps = %#v", pack.Timestamps)
	}
	if !reflect.DeepEqual(observation, original) || !reflect.DeepEqual(journalInput, journalOriginal) {
		t.Fatal("Collect mutated reader-owned data")
	}

	encoded, err := json.Marshal(pack)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"hunter2", "secret-token", "abc.def.ghi", "Environment", "ExecStart", "credentials"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("encoded pack leaked %q: %s", forbidden, encoded)
		}
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestCollectRejectsUnsafePropertiesWithoutLeakingValues(t *testing.T) {
	observation := validManagerSnapshot()
	observation.Properties = []Property{{Name: PropertyName("Environment"), Value: "TOKEN=do-not-leak"}}
	journalCalls := 0
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return observation, nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			journalCalls++
			return nil, nil
		}),
	)

	pack, err := adapter.Collect(context.Background(), "demo.service")
	if !errors.Is(err, ErrUnsafeProperty) {
		t.Fatalf("Collect() error = %v, want ErrUnsafeProperty", err)
	}
	if journalCalls != 0 {
		t.Fatalf("journal calls = %d, want 0", journalCalls)
	}
	encoded, marshalErr := json.Marshal(pack)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(encoded), "do-not-leak") || strings.Contains(err.Error(), "do-not-leak") {
		t.Fatalf("unsafe property value leaked: pack=%s error=%v", encoded, err)
	}
}

// FR-SYSD-25
func TestCollectRedactsStructuredAndCommandStyleCredentials(t *testing.T) {
	observation := validManagerSnapshot()
	observation.Properties = []Property{{Name: PropertyDescription, Value: "password quoted-property-secret"}}
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return observation, nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			return []JournalLine{
				{Message: `{"token":"json-secret","password":"quoted-secret"}`},
				{Message: `{"password":"multi word secret"}`},
				{Message: `{"password":"escaped-left\"escaped-right"}`},
				{Message: `password='single-left\'single-right'`},
				{Message: "worker --api-key cli-secret"},
				{Message: "token=Bearer bearer-secret"},
				{Message: `{"authorization":"Basic basic-secret"}`},
				{Message: `Authorization: Digest username="worker", response="digest-secret"`},
				{Message: `Cookie: session=cookie-secret; csrf=csrf-secret`},
			}, nil
		}),
	)

	pack, err := adapter.Collect(context.Background(), "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	if !pack.Redacted {
		t.Fatal("Redacted = false, want true")
	}
	encoded, err := json.Marshal(pack)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"quoted-property-secret", "json-secret", "quoted-secret", "multi word secret",
		"escaped-left", "escaped-right", "single-left", "single-right", "cli-secret",
		"bearer-secret", "basic-secret", "digest-secret", "cookie-secret", "csrf-secret",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("encoded pack leaked %q: %s", secret, encoded)
		}
	}
}

// FR-SYSD-25
func TestRedactSecretsBoundsEmbeddedHeaderValues(t *testing.T) {
	for name, test := range map[string]struct {
		input string
		want  string
	}{
		"cookie": {
			input: `request={Cookie: session=cookie-secret; csrf=csrf-secret} status=ok`,
			want:  `request={Cookie: [REDACTED]} status=ok`,
		},
		"digest authorization": {
			input: `request=[Authorization: Digest username="worker", response="digest-secret"] status=ok`,
			want:  `request=[Authorization: [REDACTED]] status=ok`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := redactSecrets(test.input); got != test.want {
				t.Fatalf("redactSecrets() = %q, want %q", got, test.want)
			}
		})
	}
}

// FR-SYSD-25
func TestRedactSecretsBoundsTopLevelAndProxyHeaderValues(t *testing.T) {
	for name, input := range map[string]string{
		"closing brace in cookie":       "Cookie: first=abc}; second=cookie-value\nhealthy=ok",
		"closing bracket in cookie":     "Cookie: first=abc]; second=cookie-value\nhealthy=ok",
		"closing parenthesis in cookie": "Cookie: first=abc); second=cookie-value\nhealthy=ok",
	} {
		t.Run(name, func(t *testing.T) {
			const want = "Cookie: [REDACTED]\nhealthy=ok"
			if got := redactSecrets(input); got != want {
				t.Fatalf("redactSecrets() = %q, want %q", got, want)
			}
		})
	}

	const proxyAuthorization = "Proxy-Authorization: Digest username=\"worker\", response=\"proxy-digest-value\"\nhealthy=ok"
	const wantProxyAuthorization = "Proxy-Authorization: [REDACTED]\nhealthy=ok"
	if got := redactSecrets(proxyAuthorization); got != wantProxyAuthorization {
		t.Fatalf("redactSecrets() = %q, want %q", got, wantProxyAuthorization)
	}
}

// FR-SYSD-25
func TestRedactSecretsPreservesUnenclosedAssignmentSuffix(t *testing.T) {
	for name, input := range map[string]string{
		"cookie":        "event cookie=session-value status=ok",
		"authorization": "event authorization=digest-value status=ok",
	} {
		t.Run(name, func(t *testing.T) {
			want := "event " + name + "=[REDACTED] status=ok"
			if got := redactSecrets(input); got != want {
				t.Fatalf("redactSecrets() = %q, want %q", got, want)
			}
		})
	}
}

// FR-SYSD-25
func TestRedactSecretsBoundsMultipartAssignmentValues(t *testing.T) {
	for name, test := range map[string]struct {
		input string
		want  string
	}{
		"cookie": {
			input: "event cookie=first=abc; second=cookie-value status=ok",
			want:  "event cookie=[REDACTED] status=ok",
		},
		"digest authorization": {
			input: `event authorization=Digest username="worker", response="digest-value" status=ok`,
			want:  `event authorization=[REDACTED] status=ok`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := redactSecrets(test.input); got != test.want {
				t.Fatalf("redactSecrets() = %q, want %q", got, test.want)
			}
		})
	}
}

// FR-SYSD-26
func TestCollectEnforcesCountFieldAndAggregateBounds(t *testing.T) {
	observation := validManagerSnapshot()
	observation.Properties = []Property{{Name: PropertyDescription, Value: strings.Repeat("p", MaxPropertyValueBytes+50)}}
	observation.DescriptorNames = make([]string, MaxDescriptorNames+5)
	for index := range observation.DescriptorNames {
		observation.DescriptorNames[index] = strings.Repeat("d", 200) + string(rune('A'+index%26))
	}
	lines := make([]JournalLine, MaxJournalLines+10)
	for index := range lines {
		lines[index] = JournalLine{Message: strings.Repeat("j", MaxJournalLineBytes+100)}
	}
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return observation, nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			return lines, nil
		}),
	)

	pack, err := adapter.Collect(context.Background(), "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	if !pack.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if len(pack.Properties) != 1 || len(pack.Properties[0].Value) > MaxPropertyValueBytes {
		t.Fatalf("property bounds = %#v", pack.Properties)
	}
	if len(pack.DescriptorNames) != MaxDescriptorNames {
		t.Fatalf("descriptor count = %d, want %d", len(pack.DescriptorNames), MaxDescriptorNames)
	}
	if len(pack.Journal) != MaxJournalLines {
		t.Fatalf("journal count = %d, want %d", len(pack.Journal), MaxJournalLines)
	}
	for index, line := range pack.Journal {
		if len(line.Message) > MaxJournalLineBytes {
			t.Fatalf("journal line %d has %d bytes", index, len(line.Message))
		}
	}
	if got := diagnosticTextBytes(pack); got > MaxPackTextBytes {
		t.Fatalf("pack text bytes = %d, want <= %d", got, MaxPackTextBytes)
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestCollectReportsManagerAndJournalFailuresWithoutUnsafeErrorTextInPack(t *testing.T) {
	managerErr := errors.New("dial failed with password=manager-secret")
	journalCalls := 0
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return ManagerSnapshot{}, managerErr
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			journalCalls++
			return nil, nil
		}),
	)

	pack, err := adapter.Collect(context.Background(), "demo.service")
	if !errors.Is(err, managerErr) || pack.ManagerReachable || pack.Unit != "demo.service" {
		t.Fatalf("Collect() = (%#v, %v)", pack, err)
	}
	if journalCalls != 0 {
		t.Fatalf("journal calls = %d, want 0", journalCalls)
	}
	encoded, marshalErr := json.Marshal(pack)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(encoded), "manager-secret") {
		t.Fatalf("manager error leaked into pack: %s", encoded)
	}

	journalErr := errors.New("journal failed with token=journal-secret")
	adapter = mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return validManagerSnapshot(), nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			return nil, journalErr
		}),
	)
	pack, err = adapter.Collect(context.Background(), "demo.service")
	if !errors.Is(err, journalErr) || !pack.ManagerReachable || len(pack.Journal) != 0 {
		t.Fatalf("Collect() = (%#v, %v)", pack, err)
	}
	encoded, marshalErr = json.Marshal(pack)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(encoded), "journal-secret") {
		t.Fatalf("journal error leaked into pack: %s", encoded)
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestCollectRejectsInvalidManagerSnapshotsBeforeReadingJournal(t *testing.T) {
	for name, mutate := range map[string]func(*ManagerSnapshot){
		"different unit": func(snapshot *ManagerSnapshot) { snapshot.State.Name = "other.service" },
		"invalid state":  func(snapshot *ManagerSnapshot) { snapshot.State.Sub = "" },
		"unsafe sub state": func(snapshot *ManagerSnapshot) {
			snapshot.State.Sub = "token=state-secret"
		},
		"invalid result": func(snapshot *ManagerSnapshot) { snapshot.Result = "success\nSECRET=value" },
		"duplicate property": func(snapshot *ManagerSnapshot) {
			snapshot.Properties = []Property{{Name: PropertyUser, Value: "a"}, {Name: PropertyUser, Value: "b"}}
		},
		"invalid timestamp": func(snapshot *ManagerSnapshot) {
			snapshot.Timestamps.ActiveEnteredAt = time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC)
		},
	} {
		t.Run(name, func(t *testing.T) {
			observation := validManagerSnapshot()
			mutate(&observation)
			journalCalls := 0
			adapter := mustAdapter(t,
				managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
					return observation, nil
				}),
				journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
					journalCalls++
					return nil, nil
				}),
			)
			if _, err := adapter.Collect(context.Background(), "demo.service"); !errors.Is(err, ErrInvalidSnapshot) {
				t.Fatalf("Collect() error = %v, want ErrInvalidSnapshot", err)
			}
			if journalCalls != 0 {
				t.Fatalf("journal calls = %d, want 0", journalCalls)
			}
		})
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestCollectHonorsCancellationBetweenReaders(t *testing.T) {
	wantErr := errors.New("diagnostics canceled")
	ctx, cancel := context.WithCancelCause(context.Background())
	journalCalls := 0
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			cancel(wantErr)
			return validManagerSnapshot(), nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			journalCalls++
			return nil, nil
		}),
	)
	if _, err := adapter.Collect(ctx, "demo.service"); !errors.Is(err, wantErr) {
		t.Fatalf("Collect() error = %v, want context cause", err)
	}
	if journalCalls != 0 {
		t.Fatalf("journal calls = %d, want 0", journalCalls)
	}

	preCanceled, preCancel := context.WithCancelCause(context.Background())
	preCancel(wantErr)
	managerCalls := 0
	adapter = mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			managerCalls++
			return validManagerSnapshot(), nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) { return nil, nil }),
	)
	if _, err := adapter.Collect(preCanceled, "demo.service"); !errors.Is(err, wantErr) {
		t.Fatalf("Collect() error = %v, want context cause", err)
	}
	if managerCalls != 0 {
		t.Fatalf("manager calls = %d, want 0", managerCalls)
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestNewAdapterRejectsNilReaders(t *testing.T) {
	validManager := managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
		return validManagerSnapshot(), nil
	})
	validJournal := journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
		return nil, nil
	})
	var nilManager ManagerReader
	var typedNilManager *pointerManagerReader
	var nilJournal JournalReader
	var typedNilJournal *pointerJournalReader

	for name, readers := range map[string]struct {
		manager ManagerReader
		journal JournalReader
	}{
		"nil manager":       {manager: nilManager, journal: validJournal},
		"typed nil manager": {manager: typedNilManager, journal: validJournal},
		"nil journal":       {manager: validManager, journal: nilJournal},
		"typed nil journal": {manager: validManager, journal: typedNilJournal},
	} {
		t.Run(name, func(t *testing.T) {
			adapter, err := NewAdapter(readers.manager, readers.journal)
			if adapter != nil || !errors.Is(err, ErrInvalidAdapter) {
				t.Fatalf("NewAdapter() = (%#v, %v), want nil ErrInvalidAdapter", adapter, err)
			}
		})
	}
}

// FR-SYSD-24, NFR-SYSD-05
func TestAdapterIsSafeForConcurrentCollection(t *testing.T) {
	adapter := mustAdapter(t,
		managerReaderFunc(func(context.Context, systemd.UnitName) (ManagerSnapshot, error) {
			return validManagerSnapshot(), nil
		}),
		journalReaderFunc(func(context.Context, systemd.UnitName, int) ([]JournalLine, error) {
			return []JournalLine{{Message: "token=secret"}}, nil
		}),
	)
	var wait sync.WaitGroup
	for range 20 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			pack, err := adapter.Collect(context.Background(), "demo.service")
			if err != nil || pack.Journal[0].Message != "token=[REDACTED]" {
				t.Errorf("Collect() = (%#v, %v)", pack, err)
			}
		}()
	}
	wait.Wait()
}

func validManagerSnapshot() ManagerSnapshot {
	return ManagerSnapshot{
		State: systemd.UnitState{
			Name:   "demo.service",
			Load:   systemd.LoadStateLoaded,
			Active: systemd.ActiveStateActive,
			Sub:    "running",
		},
		Result:       "success",
		RestartCount: 2,
	}
}

func cloneManagerSnapshot(snapshot ManagerSnapshot) ManagerSnapshot {
	snapshot.Properties = slices.Clone(snapshot.Properties)
	snapshot.DescriptorNames = slices.Clone(snapshot.DescriptorNames)
	return snapshot
}

func mustAdapter(t *testing.T, manager ManagerReader, journal JournalReader) *Adapter {
	t.Helper()
	adapter, err := NewAdapter(manager, journal)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func diagnosticTextBytes(pack Pack) int {
	total := len(pack.Result) + len(pack.Sub)
	for _, property := range pack.Properties {
		total += len(property.Value)
	}
	for _, name := range pack.DescriptorNames {
		total += len(name)
	}
	for _, line := range pack.Journal {
		total += len(line.Message)
	}
	return total
}
