// events.go: конструкторы событий с точными actor, type и content по контракту.
package journal

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

var lineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

type planContent struct {
	PlanID   string      `json:"plan_id"`
	PlanHash string      `json:"plan_hash"`
	Risk     domain.Risk `json:"risk"`
	Actions  int         `json:"actions"`
}

type decisionContent struct {
	PlanID   string `json:"plan_id"`
	PlanHash string `json:"plan_hash"`
	Decision string `json:"decision"`
	Note     string `json:"note"`
}

type verifyContent struct {
	Round        int                   `json:"round"`
	OK           bool                  `json:"ok"`
	FailedChecks int                   `json:"failed_checks"`
	Remarks      string                `json:"remarks"`
	Outcome      domain.VerdictOutcome `json:"outcome"`
}

type resultContent struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Создаёт запись смены состояния: task/system/state=<state>.
func NewTaskEvent(task domain.TaskID, state domain.State) Event {
	return Event{
		Ts:      now(),
		Task:    string(task),
		Actor:   ActorSystem,
		Type:    TypeTask,
		Content: "state=" + string(state),
	}
}

// Создаёт запись принятого плана с компактной сводкой.
func NewPlanEvent(task domain.TaskID, plan domain.Plan) Event {
	return Event{
		Ts:    now(),
		Task:  string(task),
		Actor: ActorOps,
		Type:  TypePlan,
		Content: mustJSON(planContent{
			PlanID:   plan.ID,
			PlanHash: plan.PlanHash,
			Risk:     plan.Risk,
			Actions:  len(plan.Actions),
		}),
	}
}

// Создаёт запись решения approve с заметкой человека.
func NewApprovalEvent(task domain.TaskID, d domain.Decision) Event {
	return newDecisionEvent(task, TypeApproval, domain.DecisionApprove, d)
}

// Создаёт запись решения reject с причиной в поле note.
func NewRejectionEvent(task domain.TaskID, d domain.Decision) Event {
	return newDecisionEvent(task, TypeRejection, domain.DecisionReject, d)
}

func newDecisionEvent(task domain.TaskID, typ EventType, decision string, d domain.Decision) Event {
	return Event{
		Ts:    now(),
		Task:  string(task),
		Actor: ActorHuman,
		Type:  typ,
		Content: mustJSON(decisionContent{
			PlanID:   d.PlanID,
			PlanHash: d.PlanHash,
			Decision: decision,
			Note:     lineBreaks.Replace(d.Note),
		}),
	}
}

// Создаёт запись вопроса модели человеку одной строкой.
func NewQuestionEvent(task domain.TaskID, text string) Event {
	return Event{
		Ts:      now(),
		Task:    string(task),
		Actor:   ActorOps,
		Type:    TypeQuestion,
		Content: lineBreaks.Replace(text),
	}
}

// Создаёт запись ответа или заметки человека одной строкой.
func NewReplyEvent(task domain.TaskID, text string) Event {
	return Event{
		Ts:      now(),
		Task:    string(task),
		Actor:   ActorHuman,
		Type:    TypeReply,
		Content: lineBreaks.Replace(text),
	}
}

// Создаёт запись команды с обязательным кодом возврата.
func NewCommandEvent(task domain.TaskID, actor Actor, command string, exitCode int, output, outputFile string) Event {
	code := exitCode
	return Event{
		Ts:         now(),
		Task:       string(task),
		Actor:      actor,
		Type:       TypeCommand,
		Content:    lineBreaks.Replace(command),
		ExitCode:   &code,
		Output:     output,
		OutputFile: outputFile,
	}
}

// Создаёт запись исполнения file_write с путём и артефактом вывода.
func NewFileWriteEvent(task domain.TaskID, path string, exitCode int, outputFile string) Event {
	return NewCommandEvent(task, ActorOps, "file_write "+path, exitCode, "", outputFile)
}

// Создаёт запись бэкапа: backup <path> и размер с sha256 в output.
func NewBackupEvent(task domain.TaskID, path string, size int64, sha256 string, exitCode int) Event {
	output := "size=" + strconv.FormatInt(size, 10) + " sha256=" + sha256
	return NewCommandEvent(task, ActorOps, "backup "+path, exitCode, output, "")
}

// Создаёт запись вердикта проверки с числом проваленных проверок.
func NewVerifyEvent(task domain.TaskID, verdict domain.Verdict) Event {
	failed := 0
	for _, c := range verdict.Checks {
		if !c.Pass {
			failed++
		}
	}
	return Event{
		Ts:    now(),
		Task:  string(task),
		Actor: ActorVerify,
		Type:  TypeVerify,
		Content: mustJSON(verifyContent{
			Round:        verdict.Round,
			OK:           verdict.OK,
			FailedChecks: failed,
			Remarks:      lineBreaks.Replace(verdict.Remarks),
			Outcome:      verdict.EffectiveOutcome(),
		}),
	}
}

// Создаёт запись успешного завершения задачи.
func NewResultDoneEvent(task domain.TaskID) Event {
	return Event{
		Ts:      now(),
		Task:    string(task),
		Actor:   ActorSystem,
		Type:    TypeResult,
		Content: mustJSON(resultContent{State: string(domain.StateDone)}),
	}
}

// Создаёт запись завершения задачи с кодом причины.
func NewResultFailedEvent(task domain.TaskID, reason domain.FailureReason) Event {
	return Event{
		Ts:    now(),
		Task:  string(task),
		Actor: ActorSystem,
		Type:  TypeResult,
		Content: mustJSON(resultContent{
			State:  string(domain.StateFailed),
			Reason: string(reason),
		}),
	}
}
