//go:build !linux

// launcher_other.go: заглушка песочницы на не-Linux платформах.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// LandlockABI на не-Linux сообщает недоступность Landlock.
func LandlockABI() (int, error) {
	return 0, errors.New("sandbox: Landlock is only supported on Linux")
}

// Run на не-Linux всегда отказывает: Landlock доступен только в Linux.
func (l *Launcher) Run(context.Context, Request) (Result, error) {
	return Result{}, errors.New("sandbox: Landlock is only supported on Linux")
}

// ChildMain на не-Linux сообщает об ошибке лончера и завершается кодом 125.
func ChildMain([]string) int {
	fmt.Fprintln(os.Stderr, "sandbox: Landlock is only supported on Linux")
	return 125
}
