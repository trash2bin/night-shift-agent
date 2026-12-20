// state_dir_test.go: тесты валидации и безопасной подготовки state_dir.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareStateDirCreatesPrivateDirectory(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "agent", "state")
	if err := PrepareStateDir(path); err != nil {
		t.Fatalf("PrepareStateDir: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("mode = %o, want 700", perm)
	}
	if err := PrepareStateDir(path); err != nil {
		t.Fatalf("second PrepareStateDir: %v", err)
	}
}

func TestPrepareStateDirKeepsExistingPrivateDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PrepareStateDir(path); err != nil {
		t.Fatalf("PrepareStateDir: %v", err)
	}
}

func TestPrepareStateDirRejectsLoosePermissionsWithoutChmod(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	err := PrepareStateDir(path)
	if err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("PrepareStateDir error = %v, want permission error", err)
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Fatalf("mode = %o, want unchanged 755", perm)
	}
}

func TestPrepareStateDirRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "state")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	err := PrepareStateDir(link)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("PrepareStateDir error = %v, want symlink error", err)
	}
	info, statErr := os.Stat(target)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("symlink target mode = %o, want unchanged 700", perm)
	}
}

func TestPrepareStateDirRejectsRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := PrepareStateDir(path)
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("PrepareStateDir error = %v, want directory error", err)
	}
}

func TestPrepareStateDirRejectsForeignOwnerWithoutChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := prepareStateDir(path, os.Geteuid()+1)
	if err == nil || !strings.Contains(err.Error(), "owned by uid") || !strings.Contains(err.Error(), "chown") {
		t.Fatalf("prepareStateDir error = %v, want owner error with chown hint", err)
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("mode = %o, want unchanged 700", perm)
	}
}

func TestPrepareStateDirRejectsWritableParent(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "owned")
	if err := os.Mkdir(parent, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "state")
	err := PrepareStateDir(path)
	if err == nil || !strings.Contains(err.Error(), "writable by group/others") {
		t.Fatalf("PrepareStateDir error = %v, want writable ancestor error", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("state dir %s created under writable parent: %v", path, statErr)
	}
}

func TestPrepareStateDirRejectsForeignOwnerAncestor(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "owned")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "state")
	_, err := prepareStateDir(path, os.Geteuid()+1)
	if err == nil || !strings.Contains(err.Error(), "ancestor") || !strings.Contains(err.Error(), "owned by uid") {
		t.Fatalf("prepareStateDir error = %v, want ancestor owner error", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("state dir %s created with foreign-owner ancestor: %v", path, statErr)
	}
}

func TestPrepareStateDirAllowsPrivateIntermediateParent(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "owned")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "state")
	if err := PrepareStateDir(path); err != nil {
		t.Fatalf("PrepareStateDir: %v", err)
	}
}

func TestPrepareStateDirCanonicalizesIntermediateSymlink(t *testing.T) {
	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(realParent, alias); err != nil {
		t.Fatal(err)
	}
	configured := filepath.Join(alias, "state")
	canonical, err := PrepareStateDirCanonical(configured)
	if err != nil {
		t.Fatalf("PrepareStateDirCanonical: %v", err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(realParent, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if canonical != want {
		t.Fatalf("canonical = %q, want %q", canonical, want)
	}
	if strings.Contains(canonical, string(filepath.Separator)+"alias"+string(filepath.Separator)) {
		t.Fatalf("canonical still contains intermediate symlink: %q", canonical)
	}
	// Замена симлинка после проверки не должна менять канонический путь, которым пользуется сервис.
	otherParent := filepath.Join(base, "other")
	if err := os.Mkdir(otherParent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherParent, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(canonical); err != nil {
		t.Fatalf("canonical state dir became unavailable after alias swap: %v", err)
	}
}

func TestValidateResolvedStateDirRejectsInsecureCanonicalTarget(t *testing.T) {
	base := t.TempDir()
	canonicalParent := filepath.Join(base, "canonical")
	if err := os.Mkdir(canonicalParent, 0o700); err != nil {
		t.Fatal(err)
	}
	canonical := filepath.Join(canonicalParent, "state")
	if err := os.Mkdir(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(canonicalParent, alias); err != nil {
		t.Fatal(err)
	}

	resolved, err := validateResolvedStateDir(filepath.Join(alias, "state"), os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("validateResolvedStateDir(%q) = %q, %v; want canonical target mode error", alias, resolved, err)
	}
	info, statErr := os.Stat(canonical)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Fatalf("canonical target mode = %o, want unchanged 755", perm)
	}
}
