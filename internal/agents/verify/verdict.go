// verdict.go: тул submit_verdict и однократное сохранение вердикта проверки.
package verify

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

// одна проверка в аргументах submit_verdict.
type VerdictCheckInput struct {
	Name     string `json:"name" jsonschema:"minLength=1,maxLength=64"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Pass     bool   `json:"pass"`
}

// аргументы submit_verdict по контракту.
type SubmitVerdictInput struct {
	OK      bool                `json:"ok"`
	Checks  []VerdictCheckInput `json:"checks"`
	Remarks string              `json:"remarks"`
	Outcome string              `json:"outcome,omitempty" jsonschema:"enum=passed,enum=failed,enum=unachievable,enum=refused"`
}

// результат submit_verdict: вердикт принят и записан.
type SubmitVerdictOutput struct {
	Accepted bool `json:"accepted"`
}

func (t *Toolbox) submitVerdict(ctx context.Context, _ string, in SubmitVerdictInput) (SubmitVerdictOutput, error) {
	if _, err := t.requireActive(ctx); err != nil {
		return SubmitVerdictOutput{}, err
	}
	if err := validateVerdictInput(in); err != nil {
		return SubmitVerdictOutput{}, err
	}
	outcome := domain.VerdictOutcome(in.Outcome)
	verdict := domain.Verdict{
		OK:      in.OK,
		Checks:  make([]domain.Check, 0, len(in.Checks)),
		Remarks: in.Remarks,
		Outcome: outcome,
	}
	if verdict.Outcome == "" {
		verdict.Outcome = verdict.EffectiveOutcome()
	}
	for _, check := range in.Checks {
		verdict.Checks = append(verdict.Checks, domain.Check{
			Name: check.Name, Expected: check.Expected, Actual: check.Actual, Pass: check.Pass,
		})
	}
	t.verdictMu.Lock()
	defer t.verdictMu.Unlock()
	if t.verdict != nil {
		return SubmitVerdictOutput{}, errors.New("verdict already submitted")
	}
	t.verdict = &verdict
	return SubmitVerdictOutput{Accepted: true}, nil
}

func validateVerdictInput(in SubmitVerdictInput) error {
	verdict := domain.Verdict{
		OK:      in.OK,
		Checks:  make([]domain.Check, 0, len(in.Checks)),
		Remarks: in.Remarks,
		Outcome: domain.VerdictOutcome(in.Outcome),
	}
	for _, check := range in.Checks {
		name := strings.TrimSpace(check.Name)
		if name == "" {
			return errors.New("check name must not be empty")
		}
		if utf8.RuneCountInString(check.Name) > 64 {
			return errors.New("check name must not exceed 64 characters")
		}
		verdict.Checks = append(verdict.Checks, domain.Check{
			Name: check.Name, Expected: check.Expected, Actual: check.Actual, Pass: check.Pass,
		})
	}
	if !in.OK && len(in.Checks) == 0 && strings.TrimSpace(in.Remarks) == "" {
		return errors.New("ok false requires checks or remarks")
	}
	if verdict.Outcome == "" {
		verdict.Outcome = verdict.EffectiveOutcome()
	}
	return verdict.Validate()
}

// BeginSession сбрасывает вердикт прошлой verify-сессии перед новым запуском.
func (t *Toolbox) BeginSession() {
	t.verdictMu.Lock()
	defer t.verdictMu.Unlock()
	t.verdict = nil
}

// ConsumeVerdict возвращает вердикт сессии и очищает его, чтобы он не применился дважды.
func (t *Toolbox) ConsumeVerdict() (domain.Verdict, bool) {
	t.verdictMu.Lock()
	defer t.verdictMu.Unlock()
	if t.verdict == nil {
		return domain.Verdict{}, false
	}
	out := *t.verdict
	out.Checks = append([]domain.Check(nil), t.verdict.Checks...)
	t.verdict = nil
	return out, true
}

// Verdict возвращает принятый этой сессией вердикт, если он был отправлен.
func (t *Toolbox) Verdict() (domain.Verdict, bool) {
	t.verdictMu.Lock()
	defer t.verdictMu.Unlock()
	if t.verdict == nil {
		return domain.Verdict{}, false
	}
	out := *t.verdict
	out.Checks = append([]domain.Check(nil), t.verdict.Checks...)
	return out, true
}
