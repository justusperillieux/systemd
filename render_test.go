package systemd

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

// FR-SYSD-04
func TestRenderSortsSectionsAndPreservesDirectiveOrder(t *testing.T) {
	t.Parallel()

	unit := mustUnit(t, "demo.service",
		mustSection(t, "Install", mustDirective(t, "WantedBy", "multi-user.target")),
		mustSection(t, "Service",
			mustDirective(t, "ExecStartPre", "/bin/a"),
			mustDirective(t, "ExecStartPre", "/bin/b"),
			mustDirective(t, "Environment", "Z=last"),
			mustDirective(t, "Environment", "A=first"),
			mustDirective(t, "ExecStart", "/bin/true"),
		),
		mustSection(t, "Unit", mustDirective(t, "Description", "demo")),
		mustSection(t, "Path", mustDirective(t, "PathExists", "/tmp/demo")),
	)
	original := append([]Section(nil), unit.Sections...)

	var output bytes.Buffer
	if err := Render(&output, unit); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	want := "[Unit]\nDescription=demo\n\n" +
		"[Path]\nPathExists=/tmp/demo\n\n" +
		"[Service]\nExecStartPre=/bin/a\nExecStartPre=/bin/b\nEnvironment=Z=last\nEnvironment=A=first\nExecStart=/bin/true\n\n" +
		"[Install]\nWantedBy=multi-user.target\n"
	if output.String() != want {
		t.Fatalf("Render() = %q, want %q", output.String(), want)
	}
	if !reflect.DeepEqual(unit.Sections, original) {
		t.Fatalf("Render() mutated section order: got %#v, want %#v", unit.Sections, original)
	}
}

// FR-SYSD-04
func TestRenderUsesLexicalMiddleSectionOrder(t *testing.T) {
	t.Parallel()

	unit := mustUnit(t, "demo.service",
		mustSection(t, "Zeta"),
		mustSection(t, "Install"),
		mustSection(t, "Alpha"),
		mustSection(t, "Unit"),
		mustSection(t, "Service"),
	)
	var output bytes.Buffer
	if err := Render(&output, unit); err != nil {
		t.Fatal(err)
	}
	if want := "[Unit]\n\n[Alpha]\n\n[Service]\n\n[Zeta]\n\n[Install]\n"; output.String() != want {
		t.Fatalf("Render() = %q, want %q", output.String(), want)
	}
}

// FR-SYSD-04
func TestRenderRejectsInvalidDirectValuesBeforeWriting(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		unit Unit
		want error
	}{
		{
			name: "unit name",
			unit: Unit{Name: "bad", Sections: []Section{{Name: "Unit"}}},
			want: ErrInvalidUnitName,
		},
		{
			name: "missing sections",
			unit: Unit{Name: "demo.service"},
			want: ErrInvalidUnit,
		},
		{
			name: "duplicate sections",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Unit"}, {Name: "Unit"}}},
			want: ErrInvalidUnit,
		},
		{
			name: "section name",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Bad]Section"}}},
			want: ErrInvalidSection,
		},
		{
			name: "directive key",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Unit", Directives: []Directive{{Key: "Bad=Key", Value: "value"}}}}},
			want: ErrInvalidDirective,
		},
		{
			name: "directive value injection",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Service", Directives: []Directive{{Key: "ExecStart", Value: "/bin/true\nEnvironment=BAD=1"}}}}},
			want: ErrInvalidDirective,
		},
		{
			name: "adjacent directive line continuation",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Service", Directives: []Directive{
				{Key: "Description", Value: `first\`},
				{Key: "ExecStart", Value: "/bin/true"},
			}}}},
			want: ErrInvalidDirective,
		},
		{
			name: "final directive line continuation",
			unit: Unit{Name: "demo.service", Sections: []Section{{Name: "Unit", Directives: []Directive{
				{Key: "Description", Value: `final\`},
			}}}},
			want: ErrInvalidDirective,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var output bytes.Buffer
			err := Render(&output, test.unit)
			if !errors.Is(err, test.want) {
				t.Fatalf("Render() error = %v, want %v", err, test.want)
			}
			if output.Len() != 0 {
				t.Fatalf("Render() wrote %q before validation failed", output.String())
			}
		})
	}
}

// FR-SYSD-04
func TestRenderPropagatesWriterErrors(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("write failed")
	err := Render(errorWriter{err: wantErr}, mustUnit(t, "demo.service", mustSection(t, "Unit")))
	if !errors.Is(err, wantErr) {
		t.Fatalf("Render() error = %v, want %v", err, wantErr)
	}
}

// FR-SYSD-04
func TestRenderRejectsShortWrites(t *testing.T) {
	t.Parallel()

	err := Render(shortWriter{}, mustUnit(t, "demo.service", mustSection(t, "Unit")))
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Render() error = %v, want %v", err, io.ErrShortWrite)
	}
}

type errorWriter struct {
	err error
}

func (w errorWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type shortWriter struct{}

func (shortWriter) Write(value []byte) (int, error) {
	return len(value) - 1, nil
}

func mustDirective(t *testing.T, key, value string) Directive {
	t.Helper()
	directive, err := NewDirective(key, value)
	if err != nil {
		t.Fatal(err)
	}
	return directive
}

func mustSection(t *testing.T, name string, directives ...Directive) Section {
	t.Helper()
	section, err := NewSection(name, directives...)
	if err != nil {
		t.Fatal(err)
	}
	return section
}

func mustUnit(t *testing.T, name string, sections ...Section) Unit {
	t.Helper()
	unitName, err := NewUnitName(name)
	if err != nil {
		t.Fatal(err)
	}
	unit, err := NewUnit(unitName, sections...)
	if err != nil {
		t.Fatal(err)
	}
	return unit
}
