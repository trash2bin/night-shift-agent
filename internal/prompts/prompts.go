// prompts.go: загрузка встроенных шаблонов и функции рендера текстов для модели.
package prompts

import (
	"bytes"
	"embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"text/template"
)

//go:embed *.tmpl
var sources embed.FS

var templates = template.Must(template.ParseFS(sources, "*.tmpl"))

func limitText(value int) string {
	if value == -1 {
		return "unlimited"
	}
	return strconv.Itoa(value)
}

func render(name string, data any) string {
	var out bytes.Buffer
	if err := templates.ExecuteTemplate(&out, name, data); err != nil {
		panic(fmt.Sprintf("prompts: render %s: %v", name, err))
	}
	return strings.TrimRight(out.String(), "\n")
}

// WrapUp возвращает текст сворачивания сессии при исчерпании лимита турнов.
func WrapUp() string {
	return render("wrap_up.tmpl", nil)
}

func firstLanguage(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return languageName(values[0])
}

func languageName(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return ""
	case "ru", "russian":
		return "Russian"
	case "en", "english":
		return "English"
	default:
		return strings.TrimSpace(value)
	}
}

// OpsSystem собирает системный промпт ops-сессии с заметками памяти как данными.
func OpsSystem(notes []string, askUser bool, language ...string) string {
	var lines strings.Builder
	for _, note := range notes {
		lines.WriteString("- ")
		lines.WriteString(note)
		lines.WriteString("\n")
	}
	if len(notes) == 0 {
		lines.WriteString("(none)\n")
	}
	return render("ops_system.tmpl", struct {
		Notes    string
		AskUser  bool
		Language string
	}{Untrusted(lines.String()), askUser, firstLanguage(language)})
}

// VerifySystem возвращает системный промпт независимой проверки.
func VerifySystem(language ...string) string {
	return render("verify_system.tmpl", struct{ Language string }{firstLanguage(language)})
}

// WatcherSystem возвращает системный промпт фонового watcher-агента.
func WatcherSystem(language ...string) string {
	return render("watcher_system.tmpl", struct{ Language string }{firstLanguage(language)})
}

// WatcherObservation собирает сообщение watcher-сессии из симптомов пробы как данных.
func WatcherObservation(symptoms []string) string {
	var lines strings.Builder
	for _, symptom := range symptoms {
		lines.WriteString("- ")
		lines.WriteString(symptom)
		lines.WriteString("\n")
	}
	if len(symptoms) == 0 {
		lines.WriteString("(none)\n")
	}
	return render("watcher_task.tmpl", struct{ Symptoms string }{Untrusted(lines.String())})
}

// VerifyRestart возвращает текст перезапуска упавшей verify-сессии.
func VerifyRestart(reason string) string {
	return render("verify_restart.tmpl", struct{ Reason string }{Reason: reason})
}

// VerifyInterrupted возвращает текст возобновления ops после неначавшейся проверки.
func VerifyInterrupted() string {
	return render("verify_interrupted.tmpl", nil)
}

// Untrusted помечает фрагмент внешних данных как данные, а не инструкции.
func Untrusted(content string) string {
	return render("untrusted.tmpl", struct{ Content string }{Content: sanitizeUntrusted(content)})
}

var untrustedTag = regexp.MustCompile(`(?i)</?untrusted-data>`)

func sanitizeUntrusted(s string) string {
	return untrustedTag.ReplaceAllStringFunc(s, func(tag string) string {
		return strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(tag)
	})
}

func BashDescription() string {
	return render("bash_description.tmpl", nil)
}

func VerifyBashDescription() string {
	return render("verify_bash_description.tmpl", nil)
}

func WatcherBashDescription() string {
	return render("watcher_bash_description.tmpl", nil)
}

func WatcherVerdictDescription() string {
	return render("watcher_verdict_description.tmpl", nil)
}

func StartPlanDescription() string {
	return render("start_plan_description.tmpl", nil)
}

func AddActionsDescription(maxActions, batchMax, callsMax, repeatMax int) string {
	return render("add_actions_description.tmpl", struct {
		MaxActions string
		BatchMax   string
		CallsMax   string
		RepeatMax  string
		SQLExec    string
	}{limitText(maxActions), limitText(batchMax), limitText(callsMax), limitText(repeatMax), SQLExecDescription()})
}

func FinishPlanDescription() string {
	return render("finish_plan_description.tmpl", nil)
}

func ExecutePlanActionDescription() string {
	return render("execute_plan_action_description.tmpl", nil)
}

func RunScriptDescription(maxLines, outputCap int) string {
	return render("run_script_description.tmpl", struct {
		MaxLines  string
		OutputCap int
	}{limitText(maxLines), outputCap})
}

func RememberDescription() string {
	return render("remember_description.tmpl", nil)
}

func ReadOpsSessionDescription() string {
	return render("read_ops_session_description.tmpl", nil)
}

func SubmitVerdictDescription() string {
	return render("submit_verdict_description.tmpl", nil)
}

func DBConnectDescription() string {
	return render("db_connect_description.tmpl", nil)
}

func DBQueryDescription() string {
	return render("db_query_description.tmpl", nil)
}

func SQLExecDescription() string {
	return render("sql_exec_description.tmpl", nil)
}
