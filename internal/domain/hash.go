// hash.go: plan_id и plan_hash: sha256 по маршалингу действий без summary и preview.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Действие в форме для хэша: поля Action в том же порядке, preview не входит.
type hashAction struct {
	Index   int            `json:"index"`
	Kind    string         `json:"kind"`
	Command *CommandAction `json:"command,omitempty"`
	File    *FileAction    `json:"file,omitempty"`
	Script  *ScriptAction  `json:"script,omitempty"`
	SQL     *SQLAction     `json:"sql,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Repeat  int            `json:"repeat"`
}

// Возвращает hex(sha256(json.Marshal(actions))) без summary и preview.
func HashActions(actions []Action) string {
	hashed := make([]hashAction, len(actions))
	for i, a := range actions {
		hashed[i] = hashAction{
			Index:   a.Index,
			Kind:    a.Kind,
			Command: a.Command,
			File:    a.File,
			Script:  a.Script,
			SQL:     a.SQL,
			Reason:  a.Reason,
			Repeat:  a.Repeat,
		}
	}
	data, err := json.Marshal(hashed)
	if err != nil {
		panic(fmt.Sprintf("domain: hash actions: %v", err))
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Возвращает plan_id "<task>-<n>", где n — 1-based номер принятого плана.
func PlanID(task TaskID, seq int) string {
	return fmt.Sprintf("%s-%d", task, seq)
}
