package systemd

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// MaxUnitNameBytes is systemd's maximum unit-name length excluding the terminating NUL.
	MaxUnitNameBytes = 255
	// MaxDirectiveValueBytes bounds one rendered directive value.
	MaxDirectiveValueBytes = 1 << 20
)

var (
	// ErrInvalidUnitName reports a unit name that systemd cannot identify safely.
	ErrInvalidUnitName = errors.New("systemd: invalid unit name")
	// ErrInvalidDirective reports an invalid directive key or unsafe value.
	ErrInvalidDirective = errors.New("systemd: invalid directive")
	// ErrInvalidSection reports an invalid section name.
	ErrInvalidSection = errors.New("systemd: invalid section")
	// ErrInvalidUnit reports invalid unit structure, such as duplicate sections.
	ErrInvalidUnit = errors.New("systemd: invalid unit")
)

var recognizedUnitSuffixes = map[string]struct{}{
	".service":   {},
	".socket":    {},
	".device":    {},
	".mount":     {},
	".automount": {},
	".swap":      {},
	".target":    {},
	".path":      {},
	".timer":     {},
	".slice":     {},
	".scope":     {},
}

// UnitName is a normal, template, or instance systemd unit name.
type UnitName string

// Directive is one key-value assignment in a unit section.
type Directive struct {
	Key   string
	Value string
}

// Section is a named, ordered collection of directives.
type Section struct {
	Name       string
	Directives []Directive
}

// Unit is one named unit and its uniquely named sections.
type Unit struct {
	Name     UnitName
	Sections []Section
}

// NewUnitName validates and constructs a systemd unit name.
func NewUnitName(value string) (UnitName, error) {
	if err := validateUnitName(value); err != nil {
		return "", err
	}
	return UnitName(value), nil
}

// Validate verifies a normal, template, or instantiated unit name.
func (name UnitName) Validate() error {
	return validateUnitName(string(name))
}

// ValidateConcrete verifies a normal or supported instantiated unit name that
// can be passed to a manager operation. Template names require an instance
// first, and only service, socket, target, timer, and path units may have one.
func (name UnitName) ValidateConcrete() error {
	return validateConcreteUnitName(name)
}

// NewDirective validates and constructs a directive. Empty values are valid.
func NewDirective(key, value string) (Directive, error) {
	directive := Directive{Key: key, Value: value}
	if err := validateDirective(directive); err != nil {
		return Directive{}, err
	}
	return directive, nil
}

// NewSection validates and constructs a section while preserving directive order.
func NewSection(name string, directives ...Directive) (Section, error) {
	section := Section{Name: name, Directives: append([]Directive(nil), directives...)}
	if err := validateSection(section); err != nil {
		return Section{}, err
	}
	return section, nil
}

// NewUnit validates and constructs a unit. Section names must be unique.
func NewUnit(name UnitName, sections ...Section) (Unit, error) {
	unit := Unit{Name: name, Sections: cloneSections(sections)}
	if err := validateUnit(unit); err != nil {
		return Unit{}, err
	}
	return unit, nil
}

// EscapeUnitNameComponent maps slash to hyphen and encodes every UTF-8 byte
// except ASCII letters, digits, colon, underscore, and non-leading dot as a
// lowercase \xHH escape.
func EscapeUnitNameComponent(value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("%w: empty component", ErrInvalidUnitName)
	}
	if !utf8.ValidString(value) {
		return "", fmt.Errorf("%w: component is not valid UTF-8", ErrInvalidUnitName)
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("%w: component contains NUL or newline", ErrInvalidUnitName)
	}

	const hexadecimal = "0123456789abcdef"
	var escaped strings.Builder
	escaped.Grow(len(value))
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character == '/' {
			escaped.WriteByte('-')
			continue
		}
		if unitComponentByteIsSafe(character) && !(index == 0 && character == '.') {
			escaped.WriteByte(character)
			continue
		}
		escaped.WriteString("\\x")
		escaped.WriteByte(hexadecimal[character>>4])
		escaped.WriteByte(hexadecimal[character&0x0f])
	}
	return escaped.String(), nil
}

// EscapeSpecifierPercents makes percent signs literal to systemd by doubling
// each one. All other bytes are preserved; this function does not shell-quote.
func EscapeSpecifierPercents(value string) (string, error) {
	if err := validateDirectiveValue(value); err != nil {
		return "", err
	}
	percentCount := strings.Count(value, "%")
	if percentCount > MaxDirectiveValueBytes-len(value) {
		return "", fmt.Errorf("%w: escaped value exceeds %d bytes", ErrInvalidDirective, MaxDirectiveValueBytes)
	}
	if percentCount == 0 {
		return value, nil
	}
	var escaped strings.Builder
	escaped.Grow(len(value) + percentCount)
	for _, character := range value {
		if character == '%' {
			escaped.WriteByte('%')
		}
		escaped.WriteRune(character)
	}
	return escaped.String(), nil
}

func validateUnit(unit Unit) error {
	if err := validateUnitName(string(unit.Name)); err != nil {
		return err
	}
	if len(unit.Sections) == 0 {
		return fmt.Errorf("%w: no sections", ErrInvalidUnit)
	}
	seen := make(map[string]struct{}, len(unit.Sections))
	for _, section := range unit.Sections {
		if err := validateSection(section); err != nil {
			return err
		}
		if _, exists := seen[section.Name]; exists {
			return fmt.Errorf("%w: duplicate section %q", ErrInvalidUnit, section.Name)
		}
		seen[section.Name] = struct{}{}
	}
	return nil
}

func validateUnitName(value string) error {
	if value == "" {
		return fmt.Errorf("%w: empty name", ErrInvalidUnitName)
	}
	if len(value) > MaxUnitNameBytes {
		return fmt.Errorf("%w: name exceeds %d bytes", ErrInvalidUnitName, MaxUnitNameBytes)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: name is not valid UTF-8", ErrInvalidUnitName)
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("%w: name contains NUL or newline", ErrInvalidUnitName)
	}

	suffixStart := strings.LastIndexByte(value, '.')
	if suffixStart <= 0 {
		return fmt.Errorf("%w: missing stem or suffix", ErrInvalidUnitName)
	}
	if _, recognized := recognizedUnitSuffixes[value[suffixStart:]]; !recognized {
		return fmt.Errorf("%w: unrecognized suffix", ErrInvalidUnitName)
	}
	stem := value[:suffixStart]
	instanceMark := strings.IndexByte(stem, '@')
	if instanceMark == 0 || instanceMark >= 0 && strings.IndexByte(stem[instanceMark+1:], '@') >= 0 {
		return fmt.Errorf("%w: invalid template or instance", ErrInvalidUnitName)
	}
	for index := 0; index < len(stem); {
		character := stem[index]
		switch {
		case character == '@':
			if index != instanceMark {
				return fmt.Errorf("%w: invalid template or instance", ErrInvalidUnitName)
			}
			index++
		case character < utf8.RuneSelf:
			if !unitNameByteIsSafe(character) {
				return fmt.Errorf("%w: unsafe character", ErrInvalidUnitName)
			}
			index++
		default:
			return fmt.Errorf("%w: unsafe character", ErrInvalidUnitName)
		}
	}
	return nil
}

func validateConcreteUnitName(name UnitName) error {
	if err := validateUnitName(string(name)); err != nil {
		return err
	}
	switch classifyUnitName(name) {
	case unitNameTemplate:
		return fmt.Errorf("%w: template name requires an instance", ErrInvalidUnitName)
	case unitNameInstance:
		suffix := string(name)[strings.LastIndexByte(string(name), '.'):]
		switch suffix {
		case ".service", ".socket", ".target", ".timer", ".path":
		default:
			return fmt.Errorf("%w: %s units do not support instances", ErrInvalidUnitName, suffix)
		}
	}
	return nil
}

func validatePlainUnitName(name UnitName) error {
	if err := validateUnitName(string(name)); err != nil {
		return err
	}
	if classifyUnitName(name) != unitNamePlain {
		return fmt.Errorf("%w: plain unit name required", ErrInvalidUnitName)
	}
	return nil
}

func validateSliceUnitName(name UnitName) error {
	if err := validatePlainUnitName(name); err != nil {
		return err
	}
	value := string(name)
	if value == "-.slice" {
		return nil
	}
	stem, found := strings.CutSuffix(value, ".slice")
	if !found || strings.HasPrefix(stem, "-") || strings.HasSuffix(stem, "-") || strings.Contains(stem, "--") {
		return fmt.Errorf("%w: invalid slice hierarchy", ErrInvalidUnitName)
	}
	return nil
}

type unitNameForm uint8

const (
	unitNamePlain unitNameForm = iota
	unitNameTemplate
	unitNameInstance
)

func classifyUnitName(name UnitName) unitNameForm {
	value := string(name)
	stem := value[:strings.LastIndexByte(value, '.')]
	instanceMark := strings.IndexByte(stem, '@')
	if instanceMark < 0 {
		return unitNamePlain
	}
	if instanceMark == len(stem)-1 {
		return unitNameTemplate
	}
	return unitNameInstance
}

func validateSection(section Section) error {
	if !validIdentifier(section.Name) {
		return fmt.Errorf("%w: invalid name %q", ErrInvalidSection, section.Name)
	}
	for _, directive := range section.Directives {
		if err := validateDirective(directive); err != nil {
			return err
		}
	}
	return nil
}

func validateDirective(directive Directive) error {
	if !validIdentifier(directive.Key) {
		return fmt.Errorf("%w: invalid key %q", ErrInvalidDirective, directive.Key)
	}
	return validateDirectiveValue(directive.Value)
}

func validateDirectiveValue(value string) error {
	if len(value) > MaxDirectiveValueBytes {
		return fmt.Errorf("%w: value exceeds %d bytes", ErrInvalidDirective, MaxDirectiveValueBytes)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: value is not valid UTF-8", ErrInvalidDirective)
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("%w: value contains NUL or newline", ErrInvalidDirective)
	}
	trailingBackslashes := 0
	for index := len(value) - 1; index >= 0 && value[index] == '\\'; index-- {
		trailingBackslashes++
	}
	if trailingBackslashes%2 != 0 {
		return fmt.Errorf("%w: value ends with a line-continuation backslash", ErrInvalidDirective)
	}
	return nil
}

func validIdentifier(value string) bool {
	if value == "" || !asciiLetter(value[0]) {
		return false
	}
	for index := 1; index < len(value); index++ {
		character := value[index]
		if !asciiLetter(character) && !asciiDigit(character) && character != '-' {
			return false
		}
	}
	return true
}

func unitNameByteIsSafe(character byte) bool {
	return asciiLetter(character) || asciiDigit(character) || strings.ContainsRune(":_.-\\", rune(character))
}

func unitComponentByteIsSafe(character byte) bool {
	return asciiLetter(character) || asciiDigit(character) || strings.ContainsRune(":_.", rune(character))
}

func asciiLetter(character byte) bool {
	return character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z'
}

func asciiDigit(character byte) bool {
	return character >= '0' && character <= '9'
}

func cloneSections(sections []Section) []Section {
	cloned := make([]Section, len(sections))
	for index, section := range sections {
		cloned[index] = Section{
			Name:       section.Name,
			Directives: append([]Directive(nil), section.Directives...),
		}
	}
	return cloned
}
