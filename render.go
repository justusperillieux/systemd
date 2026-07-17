package systemd

import (
	"io"
	"sort"
	"strings"
)

// Render validates unit and writes its deterministic unit-file representation.
func Render(writer io.Writer, unit Unit) error {
	if err := validateUnit(unit); err != nil {
		return err
	}

	sections := append([]Section(nil), unit.Sections...)
	sort.Slice(sections, func(left, right int) bool {
		return sectionLess(sections[left].Name, sections[right].Name)
	})

	var rendered strings.Builder
	for index, section := range sections {
		if index > 0 {
			rendered.WriteByte('\n')
		}
		rendered.WriteByte('[')
		rendered.WriteString(section.Name)
		rendered.WriteString("]\n")
		for _, directive := range section.Directives {
			rendered.WriteString(directive.Key)
			rendered.WriteByte('=')
			rendered.WriteString(directive.Value)
			rendered.WriteByte('\n')
		}
	}

	output := rendered.String()
	written, err := io.WriteString(writer, output)
	if err != nil {
		return err
	}
	if written != len(output) {
		return io.ErrShortWrite
	}
	return nil
}

func sectionLess(left, right string) bool {
	if left == "Unit" {
		return right != "Unit"
	}
	if right == "Unit" {
		return false
	}
	if left == "Install" {
		return false
	}
	if right == "Install" {
		return true
	}
	return left < right
}
