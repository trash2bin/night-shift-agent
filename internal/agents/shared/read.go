// read.go: читающая команда с журналом, нормализацией таймаута и обрезкой вывода.
package shared

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/journal"
	"github.com/trash2bin/night-shift-agent/internal/target"
)

// предел краткой подписи аргументов в событиях и логах.
const ArgsSummaryMaxRunes = 200

// PositiveTimeout переводит timeout_ms в длительность и отвергает неположительные значения.
func PositiveTimeout(timeoutMS *int) (time.Duration, error) {
	if *timeoutMS <= 0 {
		return 0, errors.New("timeout_ms must be a positive integer")
	}
	const maxMillis = int64(^uint64(0)>>1) / int64(time.Millisecond)
	if int64(*timeoutMS) > maxMillis {
		return 0, errors.New("timeout_ms is too large")
	}
	return time.Duration(*timeoutMS) * time.Millisecond, nil
}

// ResolveTimeout выбирает таймаут из аргумента или дефолт и проверяет потолок.
func ResolveTimeout(timeoutMS *int, defaultTimeout, maxTimeout time.Duration) (time.Duration, error) {
	if timeoutMS == nil {
		return defaultTimeout, nil
	}
	maxMS := int(maxTimeout / time.Millisecond)
	if *timeoutMS > maxMS {
		return 0, fmt.Errorf("timeout_ms %d exceeds the configured maximum %d", *timeoutMS, maxMS)
	}
	return PositiveTimeout(timeoutMS)
}

// CapBytes обрезает байты по границе UTF-8 и сообщает, была ли обрезка.
func CapBytes(b []byte, limit int, already bool) ([]byte, bool) {
	if len(b) <= limit {
		return b, already
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return append([]byte(nil), b[:cut]...), true
}

// CapString обрезает строку по байтам, не разрывая UTF-8.
func CapString(s string, limit int, already bool) (string, bool) {
	b, truncated := CapBytes([]byte(s), limit, already)
	return string(b), truncated
}

// TruncateRunes ограничивает строку числом рун.
func TruncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// ScriptLineCount считает строки скрипта: пустая строка — ноль строк.
func ScriptLineCount(script string) int {
	if script == "" {
		return 0
	}
	count := 0
	for i := 0; i < len(script); i++ {
		if script[i] == '\n' {
			count++
		}
	}
	if script[len(script)-1] != '\n' {
		count++
	}
	return count
}

// ReadOptions параметры одного читающего вызова на целевом сервере.
type ReadOptions struct {
	TaskID    domain.TaskID
	Actor     journal.Actor
	Command   string
	Timeout   time.Duration
	OutputCap int
	Reader    target.Reader
	Recorder  *journal.Recorder
	Logger    *slog.Logger
}

// ReadCommand исполняет читающую команду, нормализует таймаут/транспорт и пишет command в журнал.
func ReadCommand(ctx context.Context, opts ReadOptions) (target.Result, error) {
	execCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	res, callErr := opts.Reader.Read(execCtx, target.ShellCommand(opts.Command))
	res, timedOut := normalizeReadResult(res, callErr, execCtx.Err())
	res.Stdout, res.Truncated = CapBytes(res.Stdout, opts.OutputCap, res.Truncated)
	res.Stderr, res.Truncated = CapBytes(res.Stderr, opts.OutputCap, res.Truncated)
	if opts.Logger != nil {
		switch {
		case timedOut:
			opts.Logger.Info("read command timed out",
				"task", string(opts.TaskID), "command", TruncateRunes(opts.Command, ArgsSummaryMaxRunes),
				"timeout", opts.Timeout, "timed_out", true, "truncated", res.Truncated)
		case res.Truncated:
			opts.Logger.Info("read command output truncated",
				"task", string(opts.TaskID), "command", TruncateRunes(opts.Command, ArgsSummaryMaxRunes),
				"exit_code", res.ExitCode, "timed_out", false, "truncated", true)
		}
	}
	exitCode := target.JournalExitCode(res, nil)
	if _, recErr := opts.Recorder.Record(
		opts.TaskID,
		opts.Actor,
		opts.Command,
		exitCode,
		res.Stdout,
		res.Stderr); recErr != nil {
		return res, fmt.Errorf("record command: %w", recErr)
	}
	return res, nil
}

func normalizeReadResult(res target.Result, callErr, ctxErr error) (target.Result, bool) {
	if res.TimedOut || target.IsTimeoutError(callErr) ||
		(callErr != nil && errors.Is(ctxErr, context.DeadlineExceeded)) {
		res.TimedOut = true
		res.ExitCode = target.TimeoutExitCode
		appendErrorStderr(&res, callErr)
		return res, true
	}
	if callErr != nil {
		res.ExitCode = target.TransportExitCode
		appendErrorStderr(&res, callErr)
		return res, false
	}
	if res.ExitCode == 0 && errors.Is(ctxErr, context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = target.TimeoutExitCode
		return res, true
	}
	return res, false
}

func appendErrorStderr(res *target.Result, err error) {
	if err == nil {
		return
	}
	if len(res.Stderr) > 0 && res.Stderr[len(res.Stderr)-1] != '\n' {
		res.Stderr = append(res.Stderr, '\n')
	}
	res.Stderr = append(res.Stderr, err.Error()...)
}
