package systemd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRepositoryReleaseContract(t *testing.T) {
	root := repositoryRoot(t)
	mod := readRepositoryFile(t, root, "go.mod")

	if !strings.Contains(mod, "\ngo 1.22\n") {
		t.Error("go.mod must declare Go 1.22 as the minimum supported version")
	}
	for _, dependency := range []string{
		"github.com/justusschock/go-concurrency v0.2.0",
		"github.com/justusschock/go-lifecycle v0.2.0",
	} {
		if !strings.Contains(mod, dependency) {
			t.Errorf("go.mod must require %s", dependency)
		}
	}
	if strings.Contains(mod, "\nreplace ") || strings.Contains(mod, "\nreplace (") {
		t.Error("go.mod must not contain replace directives")
	}
	if _, err := os.Stat(filepath.Join(root, "go.work")); !os.IsNotExist(err) {
		t.Errorf("repository must not contain go.work: %v", err)
	}
}

func TestContinuousIntegrationReleaseContract(t *testing.T) {
	root := repositoryRoot(t)
	workflow := readRepositoryFile(t, root, ".github/workflows/ci.yml")

	for _, version := range []string{"1.22.x", "1.23.x", "1.24.x", "1.25.x", "1.26.x"} {
		if !strings.Contains(workflow, version) {
			t.Errorf("CI must cover Go %s", version)
		}
	}
	for _, gate := range []string{
		"go test -race ./...",
		"go vet ./...",
		"go mod verify",
		"go mod tidy",
		"git diff --exit-code -- go.mod go.sum",
	} {
		if !strings.Contains(workflow, gate) {
			t.Errorf("CI must run %q", gate)
		}
	}
	if !strings.Contains(workflow, "secrets.GO_MODULES_TOKEN") {
		t.Error("CI must authenticate private module downloads with secrets.GO_MODULES_TOKEN")
	}
	if !strings.Contains(workflow, "GOPRIVATE") {
		t.Error("CI must configure GOPRIVATE for private modules")
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate repository contract test")
	}
	return filepath.Dir(filename)
}

func readRepositoryFile(t *testing.T, root, name string) string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(contents)
}
