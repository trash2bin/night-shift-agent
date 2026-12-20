// state.go: состояния задачи, события переходов и таблица разрешённых переходов.
package domain

// Состояние задачи в автомате жизненного цикла. Строковые значения уходят в status
// и TaskView без изменений.
type State string

const (
	StateInvestigating    State = "investigating"     // исследование: чтения и сборка черновика плана
	StateAwaitingApproval State = "awaiting_approval" // сессия запаркована на решении по плану
	StateAwaitingReply    State = "awaiting_reply"    // сессия запаркована на вопросе человеку
	StateExecuting        State = "executing"         // план одобрен, исполняются его действия
	StateVerifying        State = "verifying"         // идёт независимая проверка результата
	StateDone             State = "done"              // конечное: вердикт проверки ok: true
	StateFailed           State = "failed"            // конечное: задача завершена ошибкой

	InitialState = StateInvestigating
)

// Сообщает, относится ли значение к одному из семи состояний задачи.
func (s State) Valid() bool {
	switch s {
	case StateInvestigating, StateAwaitingApproval, StateAwaitingReply,
		StateExecuting, StateVerifying, StateDone, StateFailed:
		return true
	}
	return false
}

// Сообщает, что задача в конечном состоянии и больше не принимает решений и действий.
func (s State) IsTerminal() bool {
	return s == StateDone || s == StateFailed
}

// Сообщает, что состояние входит в активное время задачи: task_timeout идёт только здесь.
func (s State) Active() bool {
	switch s {
	case StateInvestigating, StateExecuting, StateVerifying:
		return true
	}
	return false
}

// Событие, которое двигает задачу по таблице переходов: вызов control-тула модели,
// решение человека, исход сессии модели или проверки, либо отказ.
type Event string

const (
	EventFinishPlan     Event = "finish_plan"         // finish_plan закрыл черновик и паркует сессию
	EventAskUser        Event = "ask_user"            // ask_user паркует сессию на вопросе
	EventApprove        Event = "approve"             // человек одобрил текущий план
	EventReject         Event = "reject"              // человек отклонил текущий план
	EventReply          Event = "reply"               // человек ответил на вопрос
	EventExecuteAction  Event = "execute_plan_action" // модель исполнила одобренное действие
	EventModelAnswered  Event = "model_answered"      // модель вернула ответ без вызовов тулов
	EventVerifyRejected Event = "verify_rejected"     // проверка вынесла вердикт ok: false
	EventVerifyPassed   Event = "verify_passed"       // проверка вынесла вердикт ok: true
	EventFail           Event = "fail"                // задача завершена с кодом из FailureReason
)

// Одна строка таблицы переходов: из какого состояния какое событие куда ведёт.
type Transition struct {
	From  State
	Event Event
	To    State
}

// transitions сгруппированы по исходному состоянию. У конечных состояний (done, failed) строк нет.
var transitions = []Transition{
	// Investigating: сборка черновика плана, вопрос человеку, старт одобренного действия или финал ответом.
	{From: StateInvestigating, Event: EventFinishPlan, To: StateAwaitingApproval},
	{From: StateInvestigating, Event: EventAskUser, To: StateAwaitingReply},
	{From: StateInvestigating, Event: EventExecuteAction, To: StateExecuting},
	{From: StateInvestigating, Event: EventModelAnswered, To: StateVerifying},
	{From: StateInvestigating, Event: EventFail, To: StateFailed},

	// Executing: новый план можно предложить уже в ходе исполнения; следующие действия оставляют состояние прежним.
	{From: StateExecuting, Event: EventFinishPlan, To: StateAwaitingApproval},
	{From: StateExecuting, Event: EventAskUser, To: StateAwaitingReply},
	{From: StateExecuting, Event: EventExecuteAction, To: StateExecuting},
	{From: StateExecuting, Event: EventModelAnswered, To: StateVerifying},
	{From: StateExecuting, Event: EventFail, To: StateFailed},

	// Awaiting approval: любое решение человека возобновляет ops-сессию.
	{From: StateAwaitingApproval, Event: EventApprove, To: StateInvestigating},
	{From: StateAwaitingApproval, Event: EventReject, To: StateInvestigating},
	{From: StateAwaitingApproval, Event: EventFail, To: StateFailed},

	// Awaiting reply: ответ человека возобновляет ops-сессию.
	{From: StateAwaitingReply, Event: EventReply, To: StateInvestigating},
	{From: StateAwaitingReply, Event: EventFail, To: StateFailed},

	// Verifying: отказ проверки возвращает работу ops, успешный вердикт закрывает задачу.
	{From: StateVerifying, Event: EventVerifyRejected, To: StateInvestigating},
	{From: StateVerifying, Event: EventVerifyPassed, To: StateDone},
	{From: StateVerifying, Event: EventFail, To: StateFailed},
}

// Возвращает состояние после события. Второе значение false, если переход запрещён,
// состояние или событие неизвестны, либо задача уже в done или failed.
func NextState(from State, event Event) (State, bool) {
	for _, t := range transitions {
		if t.From == from && t.Event == event {
			return t.To, true
		}
	}
	return "", false
}

// Код причины, с которым задача переходит в failed. Список закрытый;
// message собирается из кода по шаблонам docs/contracts.md.
type FailureReason string

const (
	FailureTimeout         FailureReason = "timeout"           // истекло активное время task_timeout
	FailurePlansLimit      FailureReason = "plans_limit"       // исчерпан plans_per_task
	FailureRepliesLimit    FailureReason = "replies_limit"     // исчерпан лимит replies
	FailureVerifyRounds    FailureReason = "verify_rounds"     // исчерпан verify_rounds
	FailureBudgetToolCalls FailureReason = "budget_tool_calls" // исчерпан бюджет вызовов тулов ядра
	FailureBudgetDuration  FailureReason = "budget_duration"   // истёк бюджет длительности сессии ядра
	FailureBudgetCost      FailureReason = "budget_cost"       // исчерпан денежный бюджет сессии ядра
	FailureBudgetTurns     FailureReason = "budget_turns"      // исчерпан лимит турнов сессии ядра
	FailureHostKeyMismatch FailureReason = "host_key_mismatch" // отпечаток ключа хоста не совпал с пришпиленным
	FailureSessionLost     FailureReason = "session_lost"      // не удалось восстановить сессию ядра
	FailureSSHError        FailureReason = "ssh_error"         // ошибка SSH-транспорта до сервера
	FailureLLMError        FailureReason = "llm_error"         // ошибка провайдера модели
	FailureInterrupted     FailureReason = "interrupted"       // исполнение прервано рестартом процесса
	FailureUnachievable    FailureReason = "unachievable"      // verify: задача невыполнима на сервере
	FailureRefused         FailureReason = "refused"           // verify: ops отказался выполнять задачу
)

// Сообщает, входит ли причина в закрытый список контракта.
func (r FailureReason) Valid() bool {
	switch r {
	case FailureTimeout, FailurePlansLimit, FailureRepliesLimit, FailureVerifyRounds,
		FailureBudgetToolCalls, FailureBudgetDuration, FailureBudgetCost, FailureBudgetTurns,
		FailureHostKeyMismatch, FailureSessionLost, FailureSSHError, FailureLLMError,
		FailureInterrupted, FailureUnachievable, FailureRefused:
		return true
	}
	return false
}
