// policy_linux.go: правила Landlock V4, rlimits и re-exec в интерпретатор python3.
package sandbox

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"

	"github.com/landlock-lsm/go-landlock/landlock"
	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

const (
	childExitCode = 125
	// Linux RLIMIT_NPROC = 6, в stdlib syscall константа отсутствует.
	rlimitResourceNPROC = 6
)

// ChildMain запускает дочерний лончер: применяет полученную политику Landlock, rlimits и exec python3.
func ChildMain(args []string) int {
	if len(args) != 5 {
		fmt.Fprintln(os.Stderr, "sandbox: invalid child arguments")
		return childExitCode
	}
	workspace, interpreter, scriptPath, cpuRaw, policyRaw := args[0], args[1], args[2], args[3], args[4]
	cpuSeconds, err := strconv.ParseUint(cpuRaw, 10, 64)
	if err != nil || cpuSeconds == 0 {
		fmt.Fprintln(os.Stderr, "sandbox: invalid cpu limit")
		return childExitCode
	}
	var policy Policy
	if err := json.Unmarshal([]byte(policyRaw), &policy); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: invalid policy: %v\n", err)
		return childExitCode
	}
	if err := policy.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: %v\n", err)
		return childExitCode
	}
	if err := applyLandlock(workspace, interpreter, policy); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: %v\n", err)
		return childExitCode
	}
	if err := applyRlimits(cpuSeconds, policy); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: %v\n", err)
		return childExitCode
	}
	argv := []string{interpreter, "-I", "-S", "-B", "-c", pythonPrelude, scriptPath}
	if err := syscall.Exec(interpreter, argv, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox: exec interpreter: %v\n", err)
		return childExitCode
	}
	return childExitCode
}

func applyLandlock(workspace, interpreter string, policy Policy) error {
	rules, err := policyRules(workspace, interpreter, policy)
	if err != nil {
		return err
	}
	if err := landlock.V4.Restrict(rules...); err != nil {
		return fmt.Errorf("landlock V4: %w", err)
	}
	abi, err := llsyscall.LandlockGetABIVersion()
	if err != nil {
		return fmt.Errorf("landlock ABI: %w", err)
	}
	if abi >= 10 {
		if err := landlock.V10.RestrictNet(); err != nil {
			return fmt.Errorf("landlock V10 network: %w", err)
		}
	}
	return nil
}

func applyRlimits(cpuSeconds uint64, policy Policy) error {
	limits := []struct {
		resource int
		value    uint64
	}{
		{syscall.RLIMIT_CPU, cpuSeconds},
		{syscall.RLIMIT_AS, policy.RLimitASBytes},
		{syscall.RLIMIT_FSIZE, policy.RLimitFSIZEBytes},
		{syscall.RLIMIT_NOFILE, policy.RLimitNOFILE},
		{syscall.RLIMIT_CORE, 0},
		{rlimitResourceNPROC, policy.RLimitNPROC},
	}
	for _, lim := range limits {
		rl := syscall.Rlimit{Cur: lim.value, Max: lim.value}
		if err := syscall.Setrlimit(lim.resource, &rl); err != nil {
			return fmt.Errorf("rlimit %d: %w", lim.resource, err)
		}
	}
	return nil
}

func policyRules(workspace, interpreter string, policy Policy) ([]landlock.Rule, error) {
	info, err := os.Stat(interpreter)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("sandbox: interpreter %s is not executable", interpreter)
	}
	if wsInfo, err := os.Stat(workspace); err != nil || !wsInfo.IsDir() {
		return nil, fmt.Errorf("sandbox: workspace %s is not a directory", workspace)
	}
	readDirs := map[string]struct{}{}
	for _, dir := range policy.ReadDirs {
		addExistingDir(readDirs, dir)
	}
	addExistingDir(readDirs, filepath.Dir(interpreter))
	dirPaths := sortedKeys(readDirs)
	rules := make([]landlock.Rule, 0, 8)
	if len(dirPaths) > 0 {
		rules = append(rules, landlock.PathAccess(
			landlock.AccessFSSet(llsyscall.AccessFSReadFile|llsyscall.AccessFSReadDir),
			dirPaths...,
		).IgnoreIfMissing())
	}
	if files := existingPaths(policy.ReadWriteFiles); len(files) > 0 {
		rules = append(rules, landlock.PathAccess(
			landlock.AccessFSSet(llsyscall.AccessFSReadFile|llsyscall.AccessFSWriteFile),
			files...,
		).IgnoreIfMissing())
	}
	if files := existingPaths(policy.ReadFiles); len(files) > 0 {
		rules = append(rules, landlock.PathAccess(
			landlock.AccessFSSet(llsyscall.AccessFSReadFile),
			files...,
		).IgnoreIfMissing())
	}
	execFiles := map[string]struct{}{}
	addExecFile(execFiles, interpreter)
	if resolved, err := filepath.EvalSymlinks(interpreter); err == nil {
		addExecFile(execFiles, resolved)
	}
	for _, loader := range findLoaders(policy.LoaderGlobs) {
		addExecFile(execFiles, loader)
	}
	if execPaths := sortedKeys(execFiles); len(execPaths) > 0 {
		rules = append(rules, landlock.PathAccess(
			landlock.AccessFSSet(llsyscall.AccessFSExecute|llsyscall.AccessFSReadFile),
			execPaths...,
		).IgnoreIfMissing())
	}
	writeAccess := landlock.AccessFSSet(
		llsyscall.AccessFSReadFile |
			llsyscall.AccessFSReadDir |
			llsyscall.AccessFSWriteFile |
			llsyscall.AccessFSRemoveDir |
			llsyscall.AccessFSRemoveFile |
			llsyscall.AccessFSMakeDir |
			llsyscall.AccessFSMakeReg |
			llsyscall.AccessFSMakeSym |
			llsyscall.AccessFSMakeFifo |
			llsyscall.AccessFSMakeSock |
			llsyscall.AccessFSTruncate,
	)
	rules = append(rules, landlock.PathAccess(writeAccess, workspace).WithRefer())
	return rules, nil
}

func addExistingDir(dirs map[string]struct{}, path string) {
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return
	}
	dirs[path] = struct{}{}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != path {
		dirs[resolved] = struct{}{}
	}
}

func addExecFile(files map[string]struct{}, path string) {
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	files[path] = struct{}{}
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != path {
		files[resolved] = struct{}{}
	}
}

func existingPaths(paths []string) []string {
	seen := map[string]struct{}{}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			seen[path] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

func findLoaders(patterns []string) []string {
	seen := map[string]struct{}{}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, match := range matches {
			if info, err := os.Stat(match); err == nil && !info.IsDir() {
				seen[match] = struct{}{}
			}
		}
	}
	return sortedKeys(seen)
}

func sortedKeys(items map[string]struct{}) []string {
	out := make([]string, 0, len(items))
	for item := range items {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}
