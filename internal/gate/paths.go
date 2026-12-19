// paths.go: лексические проверки путей и устройств по JSON-политике.
package gate

import (
	"path"
	"slices"
	"strings"
)

func (p *PathPolicy) isSafeDevice(raw string) bool {
	clean := path.Clean(raw)
	if slices.Contains(p.SafeDevices, clean) {
		return true
	}
	return hasAnyPrefix(clean, p.SafeDevicePrefixes)
}

func (p *PathPolicy) isNetworkDevice(raw string) bool {
	return hasAnyPrefix(path.Clean(raw), p.NetworkDevicePrefixes)
}

func (p *PathPolicy) isBlockDevice(raw string) bool {
	clean := path.Clean(raw)
	if !hasAnyPrefix(clean, p.DevicePrefixes) {
		return false
	}
	return !p.isSafeDevice(clean) && !p.isNetworkDevice(clean)
}

func (p *PathPolicy) protectedWriteRule(raw string) string {
	clean := path.Clean(raw)
	for _, spec := range p.ProtectedFiles {
		if slices.Contains(spec.Exact, clean) {
			return spec.Rule
		}
		for _, prefix := range spec.Prefixes {
			if pathWithin(clean, prefix) {
				return spec.Rule
			}
		}
		for _, suffix := range spec.Suffixes {
			if strings.HasSuffix(clean, suffix) {
				return spec.Rule
			}
		}
	}
	return ""
}

func (p *PathPolicy) isSystemRootDir(raw string) bool {
	return slices.Contains(p.SystemRoots, path.Clean(raw))
}

func (p *PathPolicy) isSystemPath(raw string) bool {
	clean := path.Clean(raw)
	for _, root := range p.SystemRoots {
		if !pathWithin(clean, root) {
			continue
		}
		if slices.ContainsFunc(p.SystemRootExceptions, func(exception string) bool {
			return pathWithin(clean, exception)
		}) {
			continue
		}
		return true
	}
	return false
}

func pathWithin(clean, root string) bool {
	if root == "/" {
		return clean == "/"
	}
	trimmed := strings.TrimSuffix(root, "/")
	return clean == trimmed || strings.HasPrefix(clean, trimmed+"/")
}

func hasAnyPrefix(value string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool {
		return strings.HasPrefix(value, prefix)
	})
}

func (p *PathPolicy) isDangerousRmTarget(raw string) bool {
	if raw == "" || hasGlobMeta(raw) || hasDotDot(raw) {
		return true
	}
	if strings.HasPrefix(raw, "~") || strings.HasPrefix(raw, "$HOME") {
		return true
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return true
	}
	return strings.HasPrefix(clean, "/")
}

// ClassifyFileWritePath проверяет путь действия file_write встроенной политикой.
func ClassifyFileWritePath(raw string) Result {
	return defaultEngine.ClassifyFileWritePath(raw)
}

// ClassifyFileWritePath проверяет путь действия file_write политикой движка.
func (e *Engine) ClassifyFileWritePath(raw string) Result {
	cause := normalizeCause(raw)
	withCause := func(res Result) Result {
		if res.Cause == "" {
			res.Cause = cause
		}
		if res.Cause == "" {
			res.Cause = res.Rule
		}
		return res
	}
	if raw == "" || strings.ContainsRune(raw, 0) || !strings.HasPrefix(raw, "/") ||
		hasDotDot(raw) || hasGlobMeta(raw) {
		return withCause(Result{Class: Forbidden, Rule: "invalid-write-path"})
	}
	if e.policy.Paths.isNetworkDevice(raw) {
		return withCause(Result{Class: Forbidden, Rule: "forbidden-network-device"})
	}
	if e.policy.Paths.isBlockDevice(raw) || e.policy.Paths.isSafeDevice(raw) {
		return withCause(Result{Class: Forbidden, Rule: "forbidden-write-device"})
	}
	if rule := e.policy.Paths.protectedWriteRule(raw); rule != "" {
		return withCause(Result{Class: Forbidden, Rule: rule})
	}
	return withCause(Result{Class: Mutate, Rule: "file-write"})
}
