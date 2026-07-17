package systemd

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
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

// EscapeUnitNameComponent encodes every UTF-8 byte except ASCII letters,
// digits, colon, underscore, and non-leading dot as a lowercase \xHH escape.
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
	instanceMarks := 0
	for index := 0; index < len(stem); {
		character := stem[index]
		switch {
		case character == '\\':
			if index+3 >= len(stem) || stem[index+1] != 'x' || !isHex(stem[index+2]) || !isHex(stem[index+3]) {
				return fmt.Errorf("%w: malformed escape", ErrInvalidUnitName)
			}
			index += 4
		case character == '@':
			instanceMarks++
			if instanceMarks > 1 || index == 0 {
				return fmt.Errorf("%w: invalid template or instance", ErrInvalidUnitName)
			}
			index++
		case character < utf8.RuneSelf:
			if !unitNameByteIsSafe(character) {
				return fmt.Errorf("%w: unsafe character", ErrInvalidUnitName)
			}
			index++
		default:
			runeValue, width := utf8.DecodeRuneInString(stem[index:])
			if runeValue == utf8.RuneError || unicode.IsControl(runeValue) || unicode.IsSpace(runeValue) {
				return fmt.Errorf("%w: unsafe character", ErrInvalidUnitName)
			}
			index += width
		}
	}
	return nil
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
	return asciiLetter(character) || asciiDigit(character) || strings.ContainsRune(":_.-", rune(character))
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

func isHex(character byte) bool {
	return asciiDigit(character) || character >= 'a' && character <= 'f' || character >= 'A' && character <= 'F'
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
