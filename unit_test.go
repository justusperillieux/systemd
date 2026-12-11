package systemd

import (
	"errors"
	"strings"
	"testing"
)

// FR-SYSD-01
func TestNewUnitNameAcceptsSystemdUnitForms(t *testing.T) {
	t.Parallel()

	tests := []string{
		"demo.service",
		"worker@.service",
		"worker@blue.service",
		"worker@blue@green.service",
		"worker@tenant\\x2fproduction.service",
		"worker\\q.service",
		"dev-disk-by\\x2duuid-123.mount",
		"-.mount",
	}
	for _, value := range tests {
		value := value
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			got, err := NewUnitName(value)
			if err != nil {
				t.Fatalf("NewUnitName(%q) error = %v", value, err)
			}
			if got != UnitName(value) {
				t.Fatalf("NewUnitName(%q) = %q", value, got)
			}
		})
	}
}

// FR-SYSD-01
func TestNewUnitNameAcceptsRecognizedSuffixes(t *testing.T) {
	t.Parallel()

	for _, suffix := range []string{
		"service", "socket", "device", "mount", "automount", "swap",
		"target", "path", "timer", "slice", "scope",
	} {
		suffix := suffix
		t.Run(suffix, func(t *testing.T) {
			t.Parallel()
			if _, err := NewUnitName("demo." + suffix); err != nil {
				t.Fatalf("NewUnitName() error = %v", err)
			}
		})
	}
}

// FR-SYSD-01
func TestNewUnitNameRejectsInvalidNames(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"empty":                 "",
		"missing stem":          ".service",
		"missing suffix":        "demo",
		"unknown suffix":        "demo.unknown",
		"slash":                 "demo/path.service",
		"space":                 "demo path.service",
		"newline":               "demo\npath.service",
		"carriage return":       "demo\rpath.service",
		"nul":                   "demo\x00path.service",
		"empty template prefix": "@.service",
		"raw non-ASCII":         "café.service",
		"invalid UTF-8":         string([]byte{'d', 'e', 'm', 'o', 0xff}) + ".service",
	}
	for name, value := range tests {
		name, value := name, value
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewUnitName(value); !errors.Is(err, ErrInvalidUnitName) {
				t.Fatalf("NewUnitName(%q) error = %v, want %v", value, err, ErrInvalidUnitName)
			}
		})
	}
}

// FR-SYSD-01
func TestNewUnitNameEnforcesSystemdByteLimit(t *testing.T) {
	t.Parallel()

	suffix := ".service"
	if _, err := NewUnitName(strings.Repeat("a", MaxUnitNameBytes-len(suffix)) + suffix); err != nil {
		t.Fatalf("maximum-length unit name error = %v", err)
	}
	if _, err := NewUnitName(strings.Repeat("a", MaxUnitNameBytes-len(suffix)+1) + suffix); !errors.Is(err, ErrInvalidUnitName) {
		t.Fatalf("oversized unit name error = %v, want %v", err, ErrInvalidUnitName)
	}
}

// FR-SYSD-01
func TestUnitNameConcreteContextRejectsTemplates(t *testing.T) {
	t.Parallel()

	for _, name := range []UnitName{
		"demo.service",
		"demo@blue.service",
		"demo@blue@green.service",
		"demo@blue.socket",
		"demo@blue.target",
		"demo@blue.timer",
		"demo@blue.path",
	} {
		if err := name.ValidateConcrete(); err != nil {
			t.Fatalf("ValidateConcrete(%q) = %v", name, err)
		}
	}
	for _, name := range []UnitName{
		"demo@.service",
		"demo@blue.device",
		"demo@blue.mount",
		"demo@blue.automount",
		"demo@blue.swap",
		"demo@blue.slice",
		"demo@blue.scope",
	} {
		if err := name.ValidateConcrete(); !errors.Is(err, ErrInvalidUnitName) {
			t.Fatalf("ValidateConcrete(%q) = %v, want %v", name, err, ErrInvalidUnitName)
		}
	}
}

// FR-SYSD-02
func TestNewDirectiveAcceptsEmptyAndMaximumValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key   string
		value string
	}{
		{key: "Environment", value: ""},
		{key: "ExecStart", value: "/bin/true --flag=value"},
		{key: "Description", value: `ends with \\`},
		{key: "Description", value: strings.Repeat("a", MaxDirectiveValueBytes)},
	}
	for _, test := range tests {
		got, err := NewDirective(test.key, test.value)
		if err != nil {
			t.Fatalf("NewDirective(%q, value length %d) error = %v", test.key, len(test.value), err)
		}
		if got != (Directive{Key: test.key, Value: test.value}) {
			t.Fatalf("NewDirective() = %#v", got)
		}
	}
}

// FR-SYSD-02
func TestNewDirectiveRejectsInvalidKeys(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"", "1ExecStart", "Exec_Start", "Exec.Start", "Exec Start", "Exec=Start", "Exec\nStart", "Exec\x00Start", string([]byte{'E', 0xff})} {
		key := key
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			if _, err := NewDirective(key, "value"); !errors.Is(err, ErrInvalidDirective) {
				t.Fatalf("NewDirective(%q, value) error = %v, want %v", key, err, ErrInvalidDirective)
			}
		})
	}
}

// FR-SYSD-02
func TestNewDirectiveRejectsUnsafeValues(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"newline injection":          "/bin/true\nEnvironment=BAD=1",
		"carriage return injection":  "/bin/true\rEnvironment=BAD=1",
		"nul":                        "before\x00after",
		"invalid UTF-8":              string([]byte{'v', 0xff}),
		"trailing line continuation": `value\`,
		"odd trailing backslashes":   `value\\\`,
		"over maximum":               strings.Repeat("a", MaxDirectiveValueBytes+1),
	}
	for name, value := range tests {
		name, value := name, value
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewDirective("ExecStart", value); !errors.Is(err, ErrInvalidDirective) {
				t.Fatalf("NewDirective() error = %v, want %v", err, ErrInvalidDirective)
			}
		})
	}
}

// FR-SYSD-02
func TestNewSectionValidatesNameAndDirectives(t *testing.T) {
	t.Parallel()

	directive, err := NewDirective("Description", "demo")
	if err != nil {
		t.Fatal(err)
	}
	section, err := NewSection("Unit", directive)
	if err != nil {
		t.Fatalf("NewSection() error = %v", err)
	}
	if section.Name != "Unit" || len(section.Directives) != 1 || section.Directives[0] != directive {
		t.Fatalf("NewSection() = %#v", section)
	}

	for _, name := range []string{"", "1Unit", "Unit Extra", "[Unit]", "Unit\nService", "Unit\x00Service", "Ünit"} {
		if _, err := NewSection(name); !errors.Is(err, ErrInvalidSection) {
			t.Fatalf("NewSection(%q) error = %v, want %v", name, err, ErrInvalidSection)
		}
	}
	if _, err := NewSection("Unit", Directive{Key: "Bad=Key", Value: "value"}); !errors.Is(err, ErrInvalidDirective) {
		t.Fatalf("NewSection() invalid directive error = %v, want %v", err, ErrInvalidDirective)
	}
}

// FR-SYSD-02
func TestNewUnitRejectsMissingAndDuplicateSections(t *testing.T) {
	t.Parallel()

	name, err := NewUnitName("demo.service")
	if err != nil {
		t.Fatal(err)
	}
	unitSection, err := NewSection("Unit")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := NewUnit(name); !errors.Is(err, ErrInvalidUnit) {
		t.Fatalf("NewUnit() without sections error = %v, want %v", err, ErrInvalidUnit)
	}
	if _, err := NewUnit(name, unitSection, unitSection); !errors.Is(err, ErrInvalidUnit) {
		t.Fatalf("NewUnit() duplicate sections error = %v, want %v", err, ErrInvalidUnit)
	}
}

// FR-SYSD-03
func TestEscapeUnitNameComponentHasNarrowByteSemantics(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"alpha_1.test:blue": "alpha_1.test:blue",
		"a-b/c":             "a\\x2db-c",
		".hidden":           "\\x2ehidden",
		"café":              "caf\\xc3\\xa9",
	}
	for input, want := range tests {
		got, err := EscapeUnitNameComponent(input)
		if err != nil {
			t.Fatalf("EscapeUnitNameComponent(%q) error = %v", input, err)
		}
		if got != want {
			t.Fatalf("EscapeUnitNameComponent(%q) = %q, want %q", input, got, want)
		}
	}
	for _, input := range []string{"", "line\nbreak", "nul\x00byte", string([]byte{0xff})} {
		if _, err := EscapeUnitNameComponent(input); !errors.Is(err, ErrInvalidUnitName) {
			t.Fatalf("EscapeUnitNameComponent(%q) error = %v, want %v", input, err, ErrInvalidUnitName)
		}
	}
}

// FR-SYSD-03
func TestEscapeSpecifierPercentsOnlyDoublesPercents(t *testing.T) {
	t.Parallel()

	got, err := EscapeSpecifierPercents("100% ready: %n \\ literal")
	if err != nil {
		t.Fatalf("EscapeSpecifierPercents() error = %v", err)
	}
	if want := "100%% ready: %%n \\ literal"; got != want {
		t.Fatalf("EscapeSpecifierPercents() = %q, want %q", got, want)
	}

	maximumInput := strings.Repeat("%", MaxDirectiveValueBytes/2)
	if got, err := EscapeSpecifierPercents(maximumInput); err != nil || len(got) != MaxDirectiveValueBytes {
		t.Fatalf("maximum escaped value length = %d, error = %v", len(got), err)
	}
	if _, err := EscapeSpecifierPercents(maximumInput + "%"); !errors.Is(err, ErrInvalidDirective) {
		t.Fatalf("oversized escaped value error = %v, want %v", err, ErrInvalidDirective)
	}
	if _, err := EscapeSpecifierPercents("bad\nvalue"); !errors.Is(err, ErrInvalidDirective) {
		t.Fatalf("unsafe value error = %v, want %v", err, ErrInvalidDirective)
	}
}
