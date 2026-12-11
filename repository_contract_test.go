package systemd

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// NFR-SYSD-03, NFR-SYSD-04
func TestRepositoryReleaseContract(t *testing.T) {
	root := repositoryRoot(t)
	mod := readRepositoryFile(t, root, "go.mod")

	if !regexp.MustCompile(`(?m)^go 1\.25$`).MatchString(mod) {
		t.Error("go.mod must declare Go 1.25 as the minimum supported version")
	}
	for _, dependency := range []string{
		"github.com/justusperillieux/concurrency v0.2.0",
		"github.com/justusperillieux/lifecycle v0.2.0",
	} {
		if !strings.Contains(mod, dependency) {
			t.Errorf("go.mod must require %s", dependency)
		}
	}
	if regexp.MustCompile(`(?m)^\s*replace\b`).MatchString(mod) {
		t.Error("go.mod must not contain replace directives")
	}

	readme := readRepositoryFile(t, root, "README.md")
	for _, required := range []string{
		"go get github.com/justusperillieux/systemd@v0.1.0",
		"Go 1.25 or newer",
	} {
		if !strings.Contains(readme, required) {
			t.Errorf("README.md must contain %q", required)
		}
	}
}

// NFR-SYSD-02, NFR-SYSD-04
func TestContinuousIntegrationReleaseContract(t *testing.T) {
	root := repositoryRoot(t)
	workflow := readRepositoryFile(t, root, ".github/workflows/ci.yml")

	for _, version := range []string{"'1.25.x'", "'oldstable'", "'stable'"} {
		if !strings.Contains(workflow, version) {
			t.Errorf("CI must cover Go %s", version)
		}
	}
	for _, gate := range []string{
		"go test -race -count=1 ./...",
		"go vet ./...",
		"go mod verify",
		"go mod tidy",
		"git diff --exit-code -- go.mod go.sum",
		"git ls-files --error-unmatch go.work",
		"GOOS=windows GOARCH=amd64 go vet ./...",
		"GOOS=linux GOARCH=386 go build ./...",
		"golangci/golangci-lint-action@",
	} {
		if !strings.Contains(workflow, gate) {
			t.Errorf("CI must run %q", gate)
		}
	}
	for _, forbidden := range []string{"pull_request_target", "secrets.", "GOPRIVATE", "GONOSUMDB"} {
		if strings.Contains(workflow, forbidden) {
			t.Errorf("CI must not contain %q; every dependency is public", forbidden)
		}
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
