// errors.go: короткие типизированные ошибки guard, валидации, состояния и устаревшего плана.
package db

import "errors"

// отказ разбора/проверки SQL до запуска psql.
type GuardError struct {
	Kind   string
	Detail string
}

func (e *GuardError) Error() string {
	if e.Detail == "" {
		return e.Kind
	}
	return e.Kind + ": " + e.Detail
}

// отказ валидации database/host/port/superuser до запуска psql.
type ValidationError struct {
	Detail string
}

func (e *ValidationError) Error() string {
	return "schema_error: " + e.Detail
}

// ошибка обращения к БД/каталогу во время предпросмотра или исполнения.
type PreconditionError struct {
	Detail string
}

func (e *PreconditionError) Error() string {
	return "precondition_failed: " + e.Detail
}

// фактическое число или состав строк не совпал с одобренным preview.
var ErrPlanStale = errors.New("plan_stale")

// ErrPlanStaleDetail оборачивает ErrPlanStale короткой причиной.
type StaleError struct {
	Detail string
}

func (e *StaleError) Error() string {
	if e.Detail == "" {
		return ErrPlanStale.Error()
	}
	return ErrPlanStale.Error() + ": " + e.Detail
}

func (e *StaleError) Unwrap() error { return ErrPlanStale }
