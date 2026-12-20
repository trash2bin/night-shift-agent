// state_dir.go: проверка выделенного пути state_dir и подготовка каталога на старте.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const stateDirMode os.FileMode = 0o700

var sharedStateDirPaths = map[string]struct{}{
	"/":                {},
	"/bin":             {},
	"/boot":            {},
	"/dev":             {},
	"/etc":             {},
	"/home":            {},
	"/lib":             {},
	"/lib64":           {},
	"/media":           {},
	"/mnt":             {},
	"/opt":             {},
	"/proc":            {},
	"/root":            {},
	"/run":             {},
	"/sbin":            {},
	"/srv":             {},
	"/sys":             {},
	"/tmp":             {},
	"/usr":             {},
	"/var":             {},
	"/var/cache":       {},
	"/var/lib":         {},
	"/var/log":         {},
	"/var/run":         {},
	"/var/spool":       {},
	"/var/tmp":         {},
	"/usr/bin":         {},
	"/usr/lib":         {},
	"/usr/local":       {},
	"/usr/share":       {},
	"/private/etc":     {},
	"/private/tmp":     {},
	"/private/var":     {},
	"/private/var/lib": {},
	"/private/var/log": {},
	"/private/var/tmp": {},
}

var forbiddenStateDirPrefixes = []string{
	"/bin",
	"/boot",
	"/dev",
	"/etc",
	"/lib",
	"/lib64",
	"/proc",
	"/run",
	"/sbin",
	"/sys",
	"/usr",
	"/private/etc",
}

// ValidateStateDirPath проверяет, что путь задаёт отдельный каталог состояния, а не общий корень.
func ValidateStateDirPath(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("must be an absolute path")
	}
	if filepath.Clean(path) != path {
		return fmt.Errorf("must be a clean absolute path (got %q)", path)
	}
	if pathDepth(path) < 2 {
		return fmt.Errorf("must be a dedicated directory, not %q", path)
	}
	if isSharedStateDirPath(path) {
		return fmt.Errorf("must be a dedicated state directory, not shared/system path %q", path)
	}
	return nil
}

func pathDepth(path string) int {
	return len(strings.Split(strings.TrimPrefix(path, "/"), "/"))
}

func isSharedStateDirPath(path string) bool {
	clean := filepath.Clean(path)
	if _, ok := sharedStateDirPaths[clean]; ok {
		return true
	}
	for _, prefix := range forbiddenStateDirPrefixes {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return true
		}
	}
	return false
}

// PrepareStateDir проверяет путь и создаёт отсутствующий каталог с 0700; существующий
// каталог не меняется и должен принадлежать текущему UID и уже иметь ровно 0700.
func PrepareStateDir(path string) error {
	_, err := PrepareStateDirCanonical(path)
	return err
}

// PrepareStateDirCanonical проверяет state_dir и возвращает канонический путь, который
// сервис обязан использовать дальше, чтобы замена промежуточного симлинка не меняла цель.
func PrepareStateDirCanonical(path string) (string, error) {
	return prepareStateDir(path, os.Geteuid())
}

func prepareStateDir(path string, uid int) (string, error) {
	if err := ValidateStateDirPath(path); err != nil {
		return "", fmt.Errorf("state dir %s: %w", path, err)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := validateResolvedStateDir(path, uid); err != nil {
			return "", err
		}
		if err := os.MkdirAll(path, stateDirMode); err != nil {
			return "", fmt.Errorf("state dir %s: %w", path, err)
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "", fmt.Errorf("state dir %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("state dir %s: must not be a symlink", path)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("state dir %s: must be a directory", path)
	}
	if err := checkStateDirOwner(path, info, uid); err != nil {
		return "", err
	}
	if perm := info.Mode().Perm(); perm != stateDirMode {
		return "", fmt.Errorf("state dir %s: mode %04o is not 0700; run chmod 700 %s", path, perm, path)
	}
	resolved, err := validateResolvedStateDir(path, uid)
	if err != nil {
		return "", err
	}
	if err := checkStateDirTarget(resolved, uid, false); err != nil {
		return "", err
	}
	return resolved, nil
}

func checkStateDirOwner(path string, info os.FileInfo, uid int) error {
	owner, ok := stateDirOwnerUID(info)
	if !ok {
		return fmt.Errorf("state dir %s: cannot determine owner", path)
	}
	if owner != uid {
		return fmt.Errorf("state dir %s: owned by uid %d, want uid %d; run chown %d %s",
			path, owner, uid, uid, path)
	}
	return nil
}

func validateResolvedStateDir(path string, uid int) (string, error) {
	resolved, err := resolvedStateDirPath(path)
	if err != nil {
		return "", fmt.Errorf("state dir %s: %w", path, err)
	}
	if err := ValidateStateDirPath(resolved); err != nil {
		return "", fmt.Errorf("state dir %s resolves to %s: %w", path, resolved, err)
	}
	if err := checkStateDirTarget(resolved, uid, true); err != nil {
		return "", err
	}
	if err := checkStateDirAncestors(resolved, uid); err != nil {
		return "", fmt.Errorf("state dir %s: %w", path, err)
	}
	return resolved, nil
}

func checkStateDirTarget(path string, uid int, allowMissing bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && allowMissing {
		return nil
	}
	if err != nil {
		return fmt.Errorf("state dir %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("state dir %s: must not be a symlink", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("state dir %s: must be a directory", path)
	}
	if err := checkStateDirOwner(path, info, uid); err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm != stateDirMode {
		return fmt.Errorf("state dir %s: mode %04o is not 0700; run chmod 700 %s", path, perm, path)
	}
	return nil
}

// checkStateDirAncestors не даёт другому пользователю переименовать state_dir:
// каждый существующий предок должен принадлежать root или текущему UID и не быть
// доступен на запись группе/остальным, кроме безопасного sticky-каталога (например /tmp).
func checkStateDirAncestors(path string, uid int) error {
	dir := filepath.Dir(path)
	for {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return nil
			}
			dir = parent
			continue
		}
		if err != nil {
			return fmt.Errorf("ancestor %s: %w", dir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("ancestor %s must not be a symlink", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("ancestor %s is not a directory", dir)
		}
		owner, ok := stateDirOwnerUID(info)
		if !ok {
			return fmt.Errorf("ancestor %s: cannot determine owner", dir)
		}
		if owner != 0 && owner != uid {
			return fmt.Errorf("ancestor %s owned by uid %d, want root or uid %d", dir, owner, uid)
		}
		perm := info.Mode().Perm()
		if perm&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return fmt.Errorf("ancestor %s mode %04o is writable by group/others", dir, perm)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func resolvedStateDirPath(path string) (string, error) {
	current := path
	var suffix []string
	for {
		if _, err := os.Lstat(current); err == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			for _, part := range slices.Backward(suffix) {
				resolved = filepath.Join(resolved, part)
			}
			return resolved, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("no existing parent for %s", path)
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}
