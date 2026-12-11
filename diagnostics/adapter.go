// Package diagnostics collects bounded, redacted systemd diagnostic packs.
// Its data-only contracts intentionally exclude environment values, command
// arguments, credentials, and arbitrary journal fields.
package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	systemd "github.com/justusperillieux/systemd"
	"github.com/justusperillieux/systemd/custody"
)

const (
	// MaxJournalLines bounds the number of newest-first journal messages in a
	// pack.
	MaxJournalLines = 100
	// MaxJournalLineBytes bounds one redacted journal message.
	MaxJournalLineBytes = 4 << 10
	// MaxPropertyValueBytes bounds one redacted safe-property value.
	MaxPropertyValueBytes = 1 << 10
	// MaxDescriptorNames bounds descriptor metadata in one pack.
	MaxDescriptorNames = 128
	// MaxPackTextBytes bounds all variable text retained by one pack.
	MaxPackTextBytes = 64 << 10
)

var (
	// ErrInvalidAdapter reports a missing manager or journal reader.
	ErrInvalidAdapter = errors.New("systemd diagnostics: invalid adapter")
	// ErrInvalidSnapshot reports invalid or inconsistent manager or journal
	// data.
	ErrInvalidSnapshot = errors.New("systemd diagnostics: invalid snapshot")
	// ErrUnsafeProperty reports a property outside the package allowlist.
	ErrUnsafeProperty = errors.New("systemd diagnostics: unsafe property")
)

const credentialNamePattern = `password|passwd|token|access[-_]?token|refresh[-_]?token|secret|client[-_]?secret|credential|api[-_]?key|private[-_]?key|session[-_]?id|cookie`
const sensitiveNamePattern = credentialNamePattern + `|authorization`
const digestParameterPattern = `[A-Za-z0-9_-]+[ \t]*=[ \t]*(?:"(?:\\.|[^"\\])*"|[^, \t\r\n]+)`

var (
	headerCredentialPrefix        = regexp.MustCompile(`(?i)(?:proxy-authorization|authorization|cookie)\b[ \t]*[:=][ \t]*`)
	multipartCookieAssignment     = regexp.MustCompile(`(?i)(\bcookie[ \t]*=[ \t]*)[^; \t\r\n]+(?:[ \t]*;[ \t]*[^; \t\r\n]+)+`)
	digestAuthorizationAssignment = regexp.MustCompile(`(?i)(\b(?:proxy-)?authorization[ \t]*=[ \t]*)digest\b[ \t]+` + digestParameterPattern + `(?:[ \t]*,[ \t]*` + digestParameterPattern + `)*`)
	doubleQuotedCredential        = regexp.MustCompile(`(?i)(["']?\b(` + sensitiveNamePattern + `)\b["']?([[:space:]]*[:=][[:space:]]*|[[:space:]]+)")((?:\\.|[^"\\])*)`)
	singleQuotedCredential        = regexp.MustCompile(`(?i)(["']?\b(` + sensitiveNamePattern + `)\b["']?([[:space:]]*[:=][[:space:]]*|[[:space:]]+)')((?:\\.|[^'\\])*)`)
	unquotedCredential            = regexp.MustCompile(`(?i)(["']?\b(` + sensitiveNamePattern + `)\b["']?([[:space:]]*[:=][[:space:]]*|[[:space:]]+))[^"'[:space:],;}]+`)
	bearerPattern                 = regexp.MustCompile(`(?i)\bbearer[[:space:]]+[^"'[:space:],;}]+`)
)

// PropertyName identifies one explicitly admitted systemd property.
type PropertyName string

const (
	PropertyDescription   PropertyName = "Description"
	PropertyServiceType   PropertyName = "Type"
	PropertyRestartPolicy PropertyName = "Restart"
	PropertySlice         PropertyName = "Slice"
	PropertyUser          PropertyName = "User"
	PropertyGroup         PropertyName = "Group"
)

// Property is one allowlisted, redacted manager property.
type Property struct {
	Name  PropertyName `json:"name"`
	Value string       `json:"value"`
}

// Timestamps contains the fixed set of unit transition timestamps admitted to
// a diagnostic pack.
type Timestamps struct {
	ActiveEnteredAt   time.Time `json:"active_entered_at"`
	ActiveExitedAt    time.Time `json:"active_exited_at"`
	InactiveEnteredAt time.Time `json:"inactive_entered_at"`
	InactiveExitedAt  time.Time `json:"inactive_exited_at"`
}

// ManagerSnapshot is the narrow, safe input returned by ManagerReader. It has
// no representation for environment values or command arguments.
type ManagerSnapshot struct {
	State           systemd.UnitState
	Result          string
	Timestamps      Timestamps
	RestartCount    uint64
	Properties      []Property
	DescriptorNames []string
}

// JournalLine contains only the timestamp and message fields admitted from a
// journal record.
type JournalLine struct {
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message"`
}

// ManagerReader returns one safe unit snapshot. Implementations should select
// only the fields represented by ManagerSnapshot at their systemd boundary.
type ManagerReader interface {
	Diagnostics(context.Context, systemd.UnitName) (ManagerSnapshot, error)
}

// JournalReader returns newest-first timestamp/message pairs. limit is the
// maximum requested count plus one item used to detect truncation; Adapter
// enforces its own hard limit even if a reader returns more.
type JournalReader interface {
	Lines(context.Context, systemd.UnitName, int) ([]JournalLine, error)
}

// Pack is a bounded data-only diagnostic result. Collection errors are
// returned separately and are never copied into the pack.
type Pack struct {
	Unit             systemd.UnitName    `json:"unit"`
	ManagerReachable bool                `json:"manager_reachable"`
	Load             systemd.LoadState   `json:"load"`
	Active           systemd.ActiveState `json:"active"`
	Sub              string              `json:"sub"`
	Result           string              `json:"result"`
	Timestamps       Timestamps          `json:"timestamps"`
	RestartCount     uint64              `json:"restart_count"`
	Properties       []Property          `json:"properties"`
	DescriptorNames  []string            `json:"descriptor_names"`
	Journal          []JournalLine       `json:"journal"`
	Redacted         bool                `json:"redacted"`
	Truncated        bool                `json:"truncated"`
}

// Adapter collects diagnostic packs and is safe for concurrent use when its
// readers are safe for concurrent use.
type Adapter struct {
	manager ManagerReader
	journal JournalReader
}

// NewAdapter creates a bounded diagnostics adapter.
func NewAdapter(manager ManagerReader, journal JournalReader) (*Adapter, error) {
	if isNilReader(manager) {
		return nil, fmt.Errorf("%w: nil manager reader", ErrInvalidAdapter)
	}
	if isNilReader(journal) {
		return nil, fmt.Errorf("%w: nil journal reader", ErrInvalidAdapter)
	}
	return &Adapter{manager: manager, journal: journal}, nil
}

// Collect reads, validates, redacts, and bounds diagnostics for name. If a
// reader fails, the returned partial pack contains no error text.
func (adapter *Adapter) Collect(ctx context.Context, name systemd.UnitName) (Pack, error) {
	pack := emptyPack(name)
	if adapter == nil || isNilReader(adapter.manager) || isNilReader(adapter.journal) {
		return pack, ErrInvalidAdapter
	}
	if err := context.Cause(ctx); err != nil {
		return pack, err
	}
	if err := name.ValidateConcrete(); err != nil {
		return pack, fmt.Errorf("%w: unit name: %w", ErrInvalidSnapshot, err)
	}

	snapshot, err := adapter.manager.Diagnostics(ctx, name)
	if err != nil {
		return pack, fmt.Errorf("read systemd diagnostics: %w", err)
	}
	pack.ManagerReachable = true
	if err := context.Cause(ctx); err != nil {
		return pack, err
	}
	if err := validateManagerSnapshot(name, snapshot); err != nil {
		return pack, err
	}

	snapshot = canonicalManagerSnapshot(snapshot)
	pack.Load = snapshot.State.Load
	pack.Active = snapshot.State.Active
	pack.Sub = snapshot.State.Sub
	pack.Timestamps = canonicalTimestamps(snapshot.Timestamps)
	pack.RestartCount = snapshot.RestartCount

	budget := newTextBudget(pack)
	pack.Result = addText(&budget, snapshot.Result, systemd.MaxUnitNameBytes, &pack)
	pack.Properties = make([]Property, 0, len(snapshot.Properties))
	for _, property := range snapshot.Properties {
		if err := context.Cause(ctx); err != nil {
			return pack, err
		}
		budget.consume(len(property.Name))
		pack.Properties = append(pack.Properties, Property{
			Name:  property.Name,
			Value: addText(&budget, property.Value, MaxPropertyValueBytes, &pack),
		})
	}

	descriptorNames := snapshot.DescriptorNames
	if len(descriptorNames) > MaxDescriptorNames {
		descriptorNames = descriptorNames[:MaxDescriptorNames]
		pack.Truncated = true
	}
	pack.DescriptorNames = make([]string, 0, len(descriptorNames))
	for _, descriptorName := range descriptorNames {
		if err := context.Cause(ctx); err != nil {
			return pack, err
		}
		pack.DescriptorNames = append(pack.DescriptorNames, addText(&budget, descriptorName, custody.MaxDescriptorNameBytes, &pack))
	}

	lines, err := adapter.journal.Lines(ctx, name, MaxJournalLines+1)
	if err != nil {
		return pack, fmt.Errorf("read systemd journal: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return pack, err
	}
	if len(lines) > MaxJournalLines {
		lines = lines[:MaxJournalLines]
		pack.Truncated = true
	}
	pack.Journal = make([]JournalLine, 0, len(lines))
	for index, line := range lines {
		if err := context.Cause(ctx); err != nil {
			return pack, err
		}
		if err := validateTimestamp(line.Timestamp); err != nil {
			return pack, fmt.Errorf("%w: journal line %d timestamp: %w", ErrInvalidSnapshot, index, err)
		}
		remainingLines := len(lines) - index
		lineLimit := MaxJournalLineBytes
		if fairShare := budget.remaining / remainingLines; fairShare < lineLimit {
			lineLimit = fairShare
		}
		pack.Journal = append(pack.Journal, JournalLine{
			Timestamp: canonicalTimestamp(line.Timestamp),
			Message:   addText(&budget, line.Message, lineLimit, &pack),
		})
	}
	return pack, nil
}

func validateManagerSnapshot(name systemd.UnitName, snapshot ManagerSnapshot) error {
	if err := snapshot.State.Validate(); err != nil {
		return fmt.Errorf("%w: unit state: %w", ErrInvalidSnapshot, err)
	}
	if snapshot.State.Name != name {
		return fmt.Errorf("%w: requested unit %q, got %q", ErrInvalidSnapshot, name, snapshot.State.Name)
	}
	if !validLabel(string(snapshot.State.Load), false) || !validLabel(string(snapshot.State.Active), false) || !validLabel(snapshot.State.Sub, false) {
		return fmt.Errorf("%w: unsafe unit state label", ErrInvalidSnapshot)
	}
	if !validResult(snapshot.Result) {
		return fmt.Errorf("%w: invalid result", ErrInvalidSnapshot)
	}
	for field, timestamp := range map[string]time.Time{
		"active entered":   snapshot.Timestamps.ActiveEnteredAt,
		"active exited":    snapshot.Timestamps.ActiveExitedAt,
		"inactive entered": snapshot.Timestamps.InactiveEnteredAt,
		"inactive exited":  snapshot.Timestamps.InactiveExitedAt,
	} {
		if err := validateTimestamp(timestamp); err != nil {
			return fmt.Errorf("%w: %s timestamp: %w", ErrInvalidSnapshot, field, err)
		}
	}

	seenProperties := make(map[PropertyName]struct{}, len(snapshot.Properties))
	for _, property := range snapshot.Properties {
		if !safeProperty(property.Name) {
			return fmt.Errorf("%w: %w", ErrInvalidSnapshot, ErrUnsafeProperty)
		}
		if _, duplicate := seenProperties[property.Name]; duplicate {
			return fmt.Errorf("%w: duplicate property %q", ErrInvalidSnapshot, property.Name)
		}
		seenProperties[property.Name] = struct{}{}
	}

	descriptors := make([]custody.Descriptor, len(snapshot.DescriptorNames))
	for index, descriptorName := range snapshot.DescriptorNames {
		descriptors[index] = custody.Descriptor{Name: descriptorName, Number: index}
	}
	if err := custody.Validate(descriptors); err != nil {
		return fmt.Errorf("%w: descriptor names: %w", ErrInvalidSnapshot, err)
	}
	return nil
}

func safeProperty(name PropertyName) bool {
	switch name {
	case PropertyDescription, PropertyServiceType, PropertyRestartPolicy, PropertySlice, PropertyUser, PropertyGroup:
		return true
	default:
		return false
	}
}

func validResult(result string) bool {
	return validLabel(result, true)
}

func validLabel(label string, allowEmpty bool) bool {
	if label == "" {
		return allowEmpty
	}
	if len(label) > systemd.MaxUnitNameBytes || !utf8.ValidString(label) {
		return false
	}
	for _, character := range label {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || character == '-' || character == '_' || character == '.' {
			continue
		}
		return false
	}
	return true
}

func validateTimestamp(timestamp time.Time) error {
	if timestamp.IsZero() {
		return nil
	}
	_, err := timestamp.MarshalJSON()
	return err
}

func canonicalManagerSnapshot(snapshot ManagerSnapshot) ManagerSnapshot {
	snapshot.Properties = slices.Clone(snapshot.Properties)
	slices.SortFunc(snapshot.Properties, func(left, right Property) int {
		return strings.Compare(string(left.Name), string(right.Name))
	})
	snapshot.DescriptorNames = slices.Clone(snapshot.DescriptorNames)
	slices.Sort(snapshot.DescriptorNames)
	return snapshot
}

func canonicalTimestamps(timestamps Timestamps) Timestamps {
	return Timestamps{
		ActiveEnteredAt:   canonicalTimestamp(timestamps.ActiveEnteredAt),
		ActiveExitedAt:    canonicalTimestamp(timestamps.ActiveExitedAt),
		InactiveEnteredAt: canonicalTimestamp(timestamps.InactiveEnteredAt),
		InactiveExitedAt:  canonicalTimestamp(timestamps.InactiveExitedAt),
	}
}

func canonicalTimestamp(timestamp time.Time) time.Time {
	if timestamp.IsZero() {
		return time.Time{}
	}
	return timestamp.Round(0).UTC()
}

func emptyPack(name systemd.UnitName) Pack {
	return Pack{
		Unit:            name,
		Properties:      []Property{},
		DescriptorNames: []string{},
		Journal:         []JournalLine{},
	}
}

type textBudget struct {
	remaining int
}

func newTextBudget(pack Pack) textBudget {
	remaining := MaxPackTextBytes
	for _, value := range []string{string(pack.Unit), string(pack.Load), string(pack.Active), pack.Sub} {
		remaining -= len(value)
	}
	if remaining < 0 {
		remaining = 0
	}
	return textBudget{remaining: remaining}
}

func (budget *textBudget) consume(size int) {
	budget.remaining -= size
	if budget.remaining < 0 {
		budget.remaining = 0
	}
}

func addText(budget *textBudget, text string, fieldLimit int, pack *Pack) string {
	valid := strings.ToValidUTF8(text, "�")
	if valid != text {
		pack.Truncated = true
	}
	redacted := redactSecrets(valid)
	if redacted != valid {
		pack.Redacted = true
	}
	limit := fieldLimit
	if budget.remaining < limit {
		limit = budget.remaining
	}
	bounded, truncated := truncateUTF8(redacted, limit)
	if truncated {
		pack.Truncated = true
	}
	budget.consume(len(bounded))
	return bounded
}

func redactSecrets(text string) string {
	var redacted strings.Builder
	redacted.Grow(len(text))
	cursor := 0
	search := 0
	for search < len(text) {
		match := headerCredentialPrefix.FindStringIndex(text[search:])
		if match == nil {
			break
		}
		start, prefixEnd := search+match[0], search+match[1]
		if !validHeaderBoundary(text, start) || !validHeaderContext(text, start, prefixEnd) {
			search = start + 1
			continue
		}

		valueEnd := headerValueEnd(text, start, prefixEnd)
		redacted.WriteString(redactNonHeaderSecrets(text[cursor:start]))
		redacted.WriteString(text[start:prefixEnd])
		redacted.WriteString("[REDACTED]")
		cursor = valueEnd
		search = valueEnd
	}
	redacted.WriteString(redactNonHeaderSecrets(text[cursor:]))
	return redacted.String()
}

func redactNonHeaderSecrets(text string) string {
	text = multipartCookieAssignment.ReplaceAllString(text, `${1}[REDACTED]`)
	text = digestAuthorizationAssignment.ReplaceAllString(text, `${1}[REDACTED]`)
	text = bearerPattern.ReplaceAllString(text, "Bearer [REDACTED]")
	text = doubleQuotedCredential.ReplaceAllString(text, `${1}[REDACTED]`)
	text = singleQuotedCredential.ReplaceAllString(text, `${1}[REDACTED]`)
	return unquotedCredential.ReplaceAllString(text, `${1}[REDACTED]`)
}

func validHeaderBoundary(text string, index int) bool {
	if index == 0 {
		return true
	}
	switch text[index-1] {
	case ' ', '\t', '\r', '\n', '\v', '\f', '{', '[', '(':
		return true
	default:
		return false
	}
}

func validHeaderContext(text string, start, prefixEnd int) bool {
	separator := prefixEnd - 1
	for separator >= start && (text[separator] == ' ' || text[separator] == '\t') {
		separator--
	}
	if separator < start || text[separator] != '=' {
		return true
	}
	if enclosingHeaderCloser(text, start) != 0 {
		return true
	}
	for index := start - 1; index >= 0; index-- {
		switch text[index] {
		case '\r', '\n':
			return true
		case ' ', '\t':
			continue
		default:
			return false
		}
	}
	return true
}

func headerValueEnd(text string, start, prefixEnd int) int {
	lineEnd := len(text)
	if offset := strings.IndexAny(text[prefixEnd:], "\r\n"); offset >= 0 {
		lineEnd = prefixEnd + offset
	}
	closer := enclosingHeaderCloser(text, start)
	if closer == 0 {
		return lineEnd
	}
	if offset := strings.IndexByte(text[prefixEnd:lineEnd], closer); offset >= 0 {
		return prefixEnd + offset
	}
	return lineEnd
}

func enclosingHeaderCloser(text string, start int) byte {
	index := start - 1
	for index >= 0 && (text[index] == ' ' || text[index] == '\t') {
		index--
	}
	if index < 0 {
		return 0
	}
	switch text[index] {
	case '{':
		return '}'
	case '[':
		return ']'
	case '(':
		return ')'
	default:
		return 0
	}
}

func truncateUTF8(text string, limit int) (string, bool) {
	if limit >= len(text) {
		return text, false
	}
	if limit <= 0 {
		return "", len(text) != 0
	}
	for limit > 0 && !utf8.ValidString(text[:limit]) {
		limit--
	}
	return text[:limit], true
}

func isNilReader(reader any) bool {
	if reader == nil {
		return true
	}
	value := reflect.ValueOf(reader)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
