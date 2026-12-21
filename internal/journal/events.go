// events.go: конструкторы событий с точными actor, type и content по контракту.
package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

var lineBreaks = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

type planContent struct {
	PlanID   string              `json:"plan_id"`
	PlanHash string              `json:"plan_hash"`
	Summary  string              `json:"summary"`
	Risk     domain.Risk         `json:"risk"`
	RiskTags []string            `json:"risk_tags"`
	Actions  []planActionContent `json:"actions"`
}

type planActionContent struct {
	Index    int                 `json:"index"`
	Kind     string              `json:"kind"`
	Reason   string              `json:"reason,omitempty"`
	Repeat   int                 `json:"repeat"`
	Command  *planCommandContent `json:"command,omitempty"`
	File     *planFileContent    `json:"file,omitempty"`
	Script   *planScriptContent  `json:"script,omitempty"`
	SQL      *planSQLContent     `json:"sql,omitempty"`
	Backup   string              `json:"backup,omitempty"`
	Rollback string              `json:"rollback,omitempty"`
	RiskTags []string            `json:"risk_tags,omitempty"`
}

type planCommandContent struct {
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
}

type planFileContent struct {
	Path   string `json:"path"`
	Diff   string `json:"diff"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

type planScriptContent struct {
	Interpreter string `json:"interpreter"`
	Content     string `json:"content"`
}

type planSQLContent struct {
	Database string `json:"database"`
	SQL      string `json:"sql"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
}

type decisionContent struct {
	PlanID                  string `json:"plan_id"`
	PlanHash                string `json:"plan_hash"`
	Decision                string `json:"decision"`
	Note                    string `json:"note"`
	DeleteBackupAfterVerify bool   `json:"delete_backup_after_verify,omitempty"`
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

// Создаёт начальную запись задачи с исходным текстом для разбора по журналу.
func NewTaskCreatedEvent(task domain.TaskID, state domain.State, text string) Event {
	ev := NewTaskEvent(task, state)
	ev.Text = text
	return ev
}

// Создаёт запись принятого плана с полной сводкой и действиями.
func NewPlanEvent(task domain.TaskID, plan domain.Plan) Event {
	actions := make([]planActionContent, 0, len(plan.Actions))
	var riskTags []string
	seenTags := map[string]bool{}
	for _, action := range plan.Actions {
		item := planActionContent{
			Index:    action.Index,
			Kind:     action.Kind,
			Reason:   action.Reason,
			Repeat:   action.Repeat,
			Backup:   action.Preview.Backup,
			Rollback: action.Preview.Rollback,
			RiskTags: append([]string(nil), action.Preview.RiskTags...),
		}
		for _, tag := range action.Preview.RiskTags {
			if !seenTags[tag] {
				seenTags[tag] = true
				riskTags = append(riskTags, tag)
			}
		}
		switch action.Kind {
		case domain.ActionKindCommand:
			if action.Command != nil {
				argv := action.Command.Argv
				if len(action.Preview.ResolvedArgv) > 0 {
					argv = action.Preview.ResolvedArgv
				}
				item.Command = &planCommandContent{
					Argv:  append([]string(nil), argv...),
					Stdin: action.Command.Stdin,
				}
			}
		case domain.ActionKindFileWrite:
			if action.File != nil {
				sum := sha256.Sum256([]byte(action.File.Content))
				item.File = &planFileContent{
					Path:   action.File.Path,
					Diff:   action.Preview.Diff,
					SHA256: hex.EncodeToString(sum[:]),
					Size:   len(action.File.Content),
				}
			}
		case domain.ActionKindScript:
			if action.Script != nil {
				item.Script = &planScriptContent{
					Interpreter: action.Script.Interpreter,
					Content:     action.Script.Content,
				}
			}
		case domain.ActionKindSQLExec:
			if action.SQL != nil {
				item.SQL = &planSQLContent{
					Database: action.SQL.Database,
					SQL:      action.SQL.SQL,
					Host:     action.SQL.Host,
					Port:     action.SQL.Port,
				}
			}
		}
		actions = append(actions, item)
	}
	if riskTags == nil {
		riskTags = []string{}
	}
	return Event{
		Ts:    now(),
		Task:  string(task),
		Actor: ActorOps,
		Type:  TypePlan,
		Content: mustJSON(planContent{
			PlanID:   plan.ID,
			PlanHash: plan.PlanHash,
			Summary:  plan.Summary,
			Risk:     plan.Risk,
			RiskTags: riskTags,
			Actions:  actions,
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
			PlanID:                  d.PlanID,
			PlanHash:                d.PlanHash,
			Decision:                decision,
			Note:                    lineBreaks.Replace(d.Note),
			DeleteBackupAfterVerify: d.DeleteBackupAfterVerify,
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

// Создаёт запись исполнения file_write с путём, сводкой и артефактом diff.
func NewFileWriteEvent(task domain.TaskID, path string, exitCode int, output, outputFile string) Event {
	return NewCommandEvent(task, ActorOps, "file_write "+path, exitCode, output, outputFile)
}

// Создаёт запись бэкапа: backup <path> и размер с sha256 в output.
func NewBackupEvent(task domain.TaskID, path string, size int64, sha256 string, exitCode int) Event {
	output := "size=" + strconv.FormatInt(size, 10) + " sha256=" + sha256
	return NewCommandEvent(task, ActorOps, "backup "+path, exitCode, output, "")
}

// Создаёт запись бэкапа БД: database/size/sha256 в output.
func NewDBBackupEvent(task domain.TaskID, path, database string, size int64, sha256 string, exitCode int) Event {
	output := "database=" + database + " size=" + strconv.FormatInt(size, 10) + " sha256=" + sha256
	return NewCommandEvent(task, ActorOps, "backup "+path, exitCode, output, "")
}

// Создаёт запись проверки восстановления дампа.
func NewBackupVerifyEvent(task domain.TaskID, path string, ok bool) Event {
	exitCode := 0
	if !ok {
		exitCode = 1
	}
	return NewCommandEvent(task, ActorOps, "backup verify "+path, exitCode, "ok="+strconv.FormatBool(ok), "")
}

// Создаёт запись удаления бэкапа после verify: actor system, output пустой.
func NewBackupDeleteEvent(task domain.TaskID, path string, exitCode int) Event {
	return NewCommandEvent(task, ActorSystem, "backup delete "+path, exitCode, "", "")
}

// Создаёт запись sql_exec с сводкой rows/undo, краткой ошибкой и артефактом вывода.
func NewSQLExecEvent(task domain.TaskID, database, sql string, exitCode int, rows int64, undo, outputFile, errText string) Event {
	output := "rows=" + strconv.FormatInt(rows, 10) + " undo=" + undo
	if exitCode != 0 {
		output = withError(output, errText)
	}
	return NewCommandEvent(task, ActorOps, "sql_exec "+database+": "+sql, exitCode, output, outputFile)
}

// Создаёт запись db_query с явной сводкой, краткой ошибкой и артефактом вывода.
func NewDBQueryEvent(task domain.TaskID, actor Actor, database, sql string, exitCode, rows, columns int, truncated bool, outputFile, errText string) Event {
	output := "rows=" + strconv.Itoa(rows) + " columns=" + strconv.Itoa(columns) + " truncated=" + strconv.FormatBool(truncated)
	if exitCode != 0 {
		output = withError(output, errText)
	}
	return NewCommandEvent(task, actor, "db_query "+database+": "+sql, exitCode, output, outputFile)
}

// Сокращает текст ошибки до одной строки не длиннее 200 рун для поля output.
func ShortError(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.IndexAny(text, "\r\n"); idx >= 0 {
		text = strings.TrimSpace(text[:idx])
	}
	text = lineBreaks.Replace(text)
	runes := []rune(text)
	if len(runes) > 200 {
		text = string(runes[:199]) + "…"
	}
	return text
}

func withError(output, errText string) string {
	summary := ShortError(errText)
	if summary == "" {
		return output
	}
	return output + " error=" + summary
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
