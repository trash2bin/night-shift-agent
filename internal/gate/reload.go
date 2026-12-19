// reload.go: горячая перезагрузка JSON-политики и правил гейта.
package gate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

type fileStamp struct {
	exists  bool
	modTime time.Time
	size    int64
}

// Reloader хранит текущий движок и перечитывает policy/rules при изменении файлов.
type Reloader struct {
	mu          sync.Mutex
	policyPath  string
	rulesPath   string
	engine      *Engine
	policyStamp fileStamp
	rulesStamp  fileStamp
	warnings    []string
	lastErr     error
}

// NewReloader загружает политику и правила, отсутствующие файлы заменяет встроенными.
func NewReloader(policyPath, rulesPath string) (*Reloader, []string, error) {
	reloader := &Reloader{policyPath: policyPath, rulesPath: rulesPath}
	warnings, err := reloader.Reload()
	if err != nil {
		return nil, nil, err
	}
	return reloader, warnings, nil
}

// Reload принудительно перечитывает файлы; при ошибке сохраняет прошлый движок.
func (r *Reloader) Reload() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reloadLocked()
}

func (r *Reloader) reloadLocked() ([]string, error) {
	policyData, policyStamp, policyErr := readOptionalFile(r.policyPath)
	rulesData, rulesStamp, rulesErr := readOptionalFile(r.rulesPath)
	r.policyStamp = policyStamp
	r.rulesStamp = rulesStamp
	if policyErr != nil {
		err := fmt.Errorf("gate policy %s: %w", r.policyPath, policyErr)
		r.lastErr = err
		return nil, err
	}
	if rulesErr != nil {
		err := fmt.Errorf("gate rules %s: %w", r.rulesPath, rulesErr)
		r.lastErr = err
		return nil, err
	}
	policy := defaultPolicy
	if policyStamp.exists {
		parsed, err := parsePolicy(policyData)
		if err != nil {
			err = fmt.Errorf("gate policy %s: %w", r.policyPath, err)
			r.lastErr = err
			return nil, err
		}
		policy = parsed
	}
	engine, warnings, err := newEngineForPolicy(policy, rulesData, rulesStamp.exists)
	if err != nil {
		err = fmt.Errorf("gate rules %s: %w", r.rulesPath, err)
		r.lastErr = err
		return nil, err
	}
	r.engine = engine
	r.warnings = warnings
	r.lastErr = nil
	return warnings, nil
}

func (r *Reloader) reloadIfChangedLocked() {
	policyStamp, policyErr := statOptionalFile(r.policyPath)
	rulesStamp, rulesErr := statOptionalFile(r.rulesPath)
	if policyErr == nil && rulesErr == nil &&
		policyStamp == r.policyStamp && rulesStamp == r.rulesStamp {
		return
	}
	_, _ = r.reloadLocked()
}

// Classify классифицирует команду текущим движком, подхватывая изменения файлов.
func (r *Reloader) Classify(command string) Result {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.Classify(command)
}

// ClassifyFileWritePath проверяет путь file_write текущим движком с горячей перезагрузкой.
func (r *Reloader) ClassifyFileWritePath(raw string) Result {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.ClassifyFileWritePath(raw)
}

// EffectiveArgv снимает обёртки текущим движком с горячей перезагрузкой.
func (r *Reloader) EffectiveArgv(argv []string) ([]string, bool) {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.EffectiveArgv(argv)
}

// IsScriptCommand сообщает, что argv запускает оболочку или интерпретатор из политики.
func (r *Reloader) IsScriptCommand(argv []string) bool {
	r.mu.Lock()
	r.reloadIfChangedLocked()
	engine := r.engine
	r.mu.Unlock()
	return engine.IsScriptCommand(argv)
}

// Engine возвращает текущий неизменяемый снимок движка.
func (r *Reloader) Engine() *Engine {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	return r.engine
}

// LastError возвращает последнюю ошибку фоновой перезагрузки.
func (r *Reloader) LastError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}

// LastWarnings возвращает предупреждения последней успешной перезагрузки.
func (r *Reloader) LastWarnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warnings...)
}

func statOptionalFile(path string) (fileStamp, error) {
	if path == "" {
		return fileStamp{}, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, fmt.Errorf("stat %s: %w", path, err)
	}
	return fileStamp{exists: true, modTime: info.ModTime(), size: info.Size()}, nil
}

func readOptionalFile(path string) ([]byte, fileStamp, error) {
	if path == "" {
		return nil, fileStamp{}, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fileStamp{}, nil
	}
	if err != nil {
		return nil, fileStamp{}, fmt.Errorf("stat %s: %w", path, err)
	}
	stamp := fileStamp{exists: true, modTime: info.ModTime(), size: info.Size()}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, stamp, fmt.Errorf("read %s: %w", path, err)
	}
	return data, stamp, nil
}
