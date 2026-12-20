// cli.go: контрактные подкоманды ask, status, approve, reject, reply и watch.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

type createTaskRequest struct {
	Text string `json:"text"`
}

type approveRequest struct {
	Note                    string `json:"note"`
	DeleteBackupAfterVerify bool   `json:"delete_backup_after_verify,omitempty"`
}

type rejectRequest struct {
	Reason string `json:"reason"`
}

type replyRequest struct {
	Text string `json:"text"`
}

type taskIDResponse struct {
	ID string `json:"id"`
}

// Run выполняет одну контрактную подкоманду и пишет результат в stdout.
func (c *Client) Run(ctx context.Context, mode string, args []string, stdout io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	switch mode {
	case "ask":
		return c.ask(ctx, args, stdout)
	case "status":
		return c.status(ctx, args, stdout)
	case "approve":
		return c.approve(ctx, args)
	case "reject":
		return c.reject(ctx, args)
	case "reply":
		return c.reply(ctx, args)
	case "watch":
		return c.watch(ctx, args, stdout)
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
}

func (c *Client) ask(ctx context.Context, args []string, stdout io.Writer) error {
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		return errors.New("ask requires non-empty text")
	}
	var resp taskIDResponse
	if err := c.doJSON(ctx, http.MethodPost, "/tasks", createTaskRequest{Text: text}, &resp); err != nil {
		return err
	}
	if resp.ID == "" {
		return errors.New("task service returned an empty id")
	}
	_, err := fmt.Fprintln(stdout, resp.ID)
	return err
}

func (c *Client) status(ctx context.Context, args []string, stdout io.Writer) error {
	switch len(args) {
	case 0:
		var views []domain.StatusView
		if err := c.doJSON(ctx, http.MethodGet, "/tasks", nil, &views); err != nil {
			return err
		}
		if views == nil {
			views = []domain.StatusView{}
		}
		return writeJSONLine(stdout, views)
	case 1:
		id := strings.TrimSpace(args[0])
		if id == "" {
			return errors.New("status requires a non-empty task id")
		}
		var view domain.TaskView
		path := "/tasks/" + url.PathEscape(id)
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &view); err != nil {
			return err
		}
		return writeJSONLine(stdout, []domain.StatusView{domain.StatusViewOf(view)})
	default:
		return errors.New("status accepts at most one task id")
	}
}

func (c *Client) approve(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return errors.New(`approve requires <id> [--delete-db-backup-after-verify] ["<note>"]`)
	}
	id := strings.TrimSpace(args[0])
	if id == "" {
		return errors.New("approve requires a non-empty task id")
	}
	req := approveRequest{}
	noteParts := make([]string, 0, 1)
	for _, arg := range args[1:] {
		switch arg {
		case "--delete-db-backup-after-verify":
			req.DeleteBackupAfterVerify = true
		default:
			if strings.HasPrefix(arg, "--") {
				return errors.New("approve: unknown flag " + arg)
			}
			noteParts = append(noteParts, arg)
		}
	}
	if len(noteParts) > 1 {
		return errors.New(`approve requires at most one note argument`)
	}
	if len(noteParts) == 1 {
		req.Note = noteParts[0]
	}
	path := "/tasks/" + url.PathEscape(id) + "/approve"
	return c.doJSON(ctx, http.MethodPost, path, req, nil)
}

func (c *Client) reject(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errors.New(`reject requires <id> "<reason>"`)
	}
	id := strings.TrimSpace(args[0])
	if id == "" {
		return errors.New("reject requires a non-empty task id")
	}
	reason := strings.TrimSpace(strings.Join(args[1:], " "))
	if reason == "" {
		return errors.New("reject reason must not be empty")
	}
	path := "/tasks/" + url.PathEscape(id) + "/reject"
	return c.doJSON(ctx, http.MethodPost, path, rejectRequest{Reason: reason}, nil)
}

func (c *Client) reply(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errors.New(`reply requires <id> "<text>"`)
	}
	id := strings.TrimSpace(args[0])
	if id == "" {
		return errors.New("reply requires a non-empty task id")
	}
	text := strings.TrimSpace(strings.Join(args[1:], " "))
	if text == "" {
		return errors.New("reply text must not be empty")
	}
	path := "/tasks/" + url.PathEscape(id) + "/reply"
	return c.doJSON(ctx, http.MethodPost, path, replyRequest{Text: text}, nil)
}

func (c *Client) watch(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("watch requires a task id")
	}
	id := strings.TrimSpace(args[0])
	if id == "" {
		return errors.New("watch requires a non-empty task id")
	}
	path := "/tasks/" + url.PathEscape(id) + "/events"
	resp, err := c.request(ctx, http.MethodGet, path, "text/event-stream", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := checkStatus(resp); err != nil {
		return err
	}
	if _, err := io.Copy(stdout, resp.Body); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}

func writeJSONLine(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}
