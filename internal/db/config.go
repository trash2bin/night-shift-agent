// config.go: параметры и валидация подключения к PostgreSQL, пути бэкапов и метаданные.
package db

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trash2bin/night-shift-agent/internal/config"
)

var (
	databaseRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`)
	superuserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,62}$`)
	safeNameRE  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// Config хранит db_* настройки сервиса.
type Config struct {
	DefaultHost              string
	DefaultPort              int
	DefaultDatabase          string
	Superuser                string
	AllowedHosts             []string
	QueryMaxRows             int
	PreviewExamplesMax       int
	MaxRowsPerAction         int
	SnapshotMaxRows          int
	StatementTimeout         time.Duration
	LockTimeout              time.Duration
	IdleInTransactionTimeout time.Duration
	QueryTimeout             time.Duration
	ExecTimeout              time.Duration
	DumpTimeout              time.Duration
	RestoreTimeout           time.Duration
	DumpLockTimeout          time.Duration
	ReadOutputCap            int
	BackupsRoot              string
}

// Переносит db_* ключи сервисного конфига в конфиг адаптера.
func FromConfig(cfg *config.Config, backupsRoot string) Config {
	if cfg == nil {
		return Config{}
	}
	return Config{
		DefaultHost:              cfg.DBDefaultHost,
		DefaultPort:              cfg.DBDefaultPort,
		DefaultDatabase:          cfg.DBDefaultDatabase,
		Superuser:                cfg.DBSuperuser,
		AllowedHosts:             append([]string(nil), cfg.DBAllowedHosts...),
		QueryMaxRows:             cfg.DBQueryMaxRows,
		PreviewExamplesMax:       cfg.DBPreviewExamplesMax,
		MaxRowsPerAction:         cfg.DBMaxRowsPerAction,
		SnapshotMaxRows:          cfg.DBSnapshotMaxRows,
		StatementTimeout:         cfg.DBStatementTimeout.Duration(),
		LockTimeout:              cfg.DBLockTimeout.Duration(),
		IdleInTransactionTimeout: cfg.DBIdleInTxTimeout.Duration(),
		QueryTimeout:             cfg.DBQueryTimeout.Duration(),
		ExecTimeout:              cfg.DBExecTimeout.Duration(),
		DumpTimeout:              cfg.DBDumpTimeout.Duration(),
		RestoreTimeout:           cfg.DBRestoreTimeout.Duration(),
		DumpLockTimeout:          cfg.DBDumpLockTimeout.Duration(),
		ReadOutputCap:            cfg.ReadOutputCap,
		BackupsRoot:              backupsRoot,
	}
}

// Endpoint хранит эффективные параметры подключения.
type Endpoint struct {
	Database string
	Host     string
	Port     int
}

// Проверяет параметры и подставляет дефолты подключения.
func (c Config) ResolveEndpoint(database, host string, port int) (Endpoint, error) {
	if err := ValidateSuperuser(c.Superuser); err != nil {
		return Endpoint{}, err
	}
	resolved := Endpoint{Database: database, Host: host, Port: port}
	if strings.TrimSpace(resolved.Database) == "" {
		return Endpoint{}, &ValidationError{Detail: "database is required"}
	}
	if err := ValidateDatabase(resolved.Database); err != nil {
		return Endpoint{}, err
	}
	if resolved.Host == "" {
		resolved.Host = c.DefaultHost
	}
	if resolved.Port == 0 {
		resolved.Port = c.DefaultPort
	}
	if err := c.ValidateHost(resolved.Host); err != nil {
		return Endpoint{}, err
	}
	if err := ValidatePort(resolved.Port); err != nil {
		return Endpoint{}, err
	}
	return resolved, nil
}

// Проверяет замороженные database/host/port без подстановки дефолтов.
func (c Config) ResolveStoredEndpoint(database, host string, port int) (Endpoint, error) {
	if err := ValidateSuperuser(c.Superuser); err != nil {
		return Endpoint{}, err
	}
	if strings.TrimSpace(database) == "" {
		return Endpoint{}, &ValidationError{Detail: "database is required"}
	}
	if err := ValidateDatabase(database); err != nil {
		return Endpoint{}, err
	}
	if err := c.ValidateHost(host); err != nil {
		return Endpoint{}, err
	}
	if err := ValidatePort(port); err != nil {
		return Endpoint{}, err
	}
	return Endpoint{Database: database, Host: host, Port: port}, nil
}

// Проверяет простое имя базы без conninfo/DSN/инъекций.
func ValidateDatabase(name string) error {
	if name == "" || !databaseRE.MatchString(name) || strings.Contains(name, "..") ||
		strings.ContainsAny(name, " =\x00\t\r\n/") {
		return &ValidationError{Detail: "database name is invalid"}
	}
	return nil
}

// Проверяет имя PostgreSQL-роли.
func ValidateSuperuser(name string) error {
	if !superuserRE.MatchString(name) {
		return &ValidationError{Detail: "db_superuser is invalid"}
	}
	return nil
}

// Проверяет диапазон 0..65535 (0 — не передавать -p).
func ValidatePort(port int) error {
	if port < 0 || port > 65535 {
		return &ValidationError{Detail: fmt.Sprintf("port %d is out of range", port)}
	}
	return nil
}

// Проверяет host по allowlist конфига (пусто — локальный сокет).
func (c Config) ValidateHost(host string) error {
	if host == "" {
		return nil
	}
	if slices.Contains(c.AllowedHosts, host) {
		return nil
	}
	if c.DefaultHost != "" && host == c.DefaultHost {
		return nil
	}
	return &ValidationError{Detail: "host is not allowed"}
}

// Проверяет синтаксис хоста для конфига.
func ValidateHostValue(host string) bool {
	if host == "" {
		return false
	}
	if strings.ContainsAny(host, " \t\r\n\x00/") {
		return false
	}
	return net.ParseIP(strings.Trim(host, "[]")) != nil || safeNameRE.MatchString(host)
}

// Превращает имя в безопасный сегмент пути.
func SanitizeName(name string) string {
	if name != "" && safeNameRE.MatchString(name) && name != "." && name != ".." {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return sanitizeRuneByRune(name) + "_" + hex.EncodeToString(sum[:4])
}

func sanitizeRuneByRune(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "db"
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}

// Возвращает сегмент <hostport> для имени файла дампа.
func HostPortSegment(host string, port int) string {
	hostPart := "local"
	if host != "" {
		hostPart = SanitizeName(host)
	}
	return hostPart + "-" + strconv.Itoa(port)
}

// Возвращает путь дампа по контракту: <backups>/<task>/db/<plan_id>/<db>/<hostport>.dump.
func (c Config) BackupPath(task, planID string, ep Endpoint) string {
	return filepath.Join(c.BackupsRoot, task, "db", planID,
		SanitizeName(ep.Database), HostPortSegment(ep.Host, ep.Port)+".dump")
}

// Возвращает путь meta-файла рядом с дампом.
func BackupMetaPath(dumpPath string) string { return dumpPath + ".meta.json" }

// метаданные проверенного дампа.
type BackupMeta struct {
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Database string `json:"database"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Verified bool   `json:"verified"`
}

// Читает meta-файл дампа.
func ReadBackupMeta(dumpPath string) (BackupMeta, error) {
	data, err := os.ReadFile(BackupMetaPath(dumpPath))
	if err != nil {
		return BackupMeta{}, err
	}
	var meta BackupMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return BackupMeta{}, err
	}
	return meta, nil
}

// Атомарно пишет meta-файл с правами 0600.
func WriteBackupMeta(dumpPath string, meta BackupMeta) error {
	dir := filepath.Dir(dumpPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".meta-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, BackupMetaPath(dumpPath)); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// Проверяет размер и sha256 файла против meta.
func VerifyBackupFile(dumpPath string, meta BackupMeta) error {
	sum, size, err := FileSHA256(dumpPath)
	if err != nil {
		return err
	}
	if size != meta.Size || sum != meta.SHA256 {
		return fmt.Errorf("backup %s does not match meta", dumpPath)
	}
	return nil
}

// Считает sha256 и размер файла.
func FileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
