// bridge_linux.go: серверная сторона моста target_read по унаследованному fd 3 (JSONL).
package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

var errBridgeLineTooLarge = errors.New("bridge request line exceeds maximum size")

type bridgeRequest struct {
	ID      int    `json:"id"`
	Op      string `json:"op"`
	Command string `json:"command"`
}

type bridgeResponse struct {
	ID        int    `json:"id"`
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

type bridgeError struct {
	ID    int    `json:"id"`
	Error string `json:"error"`
}

// serveBridge читает запросы скрипта до закрытия сокета и отвечает по одному JSONL.
func serveBridge(ctx context.Context, conn *os.File, handler TargetReadHandler) {
	reader := bufio.NewReaderSize(conn, 4096)
	encoder := json.NewEncoder(conn)
	writeError := func(id int, message string) error {
		return encoder.Encode(bridgeError{ID: id, Error: message})
	}
	writeResponse := func(resp bridgeResponse) error {
		return encoder.Encode(resp)
	}
	count := 0
	var recent []time.Time
	for {
		line, err := readBridgeLine(reader, BridgeMaxLineBytes)
		if err != nil {
			if errors.Is(err, errBridgeLineTooLarge) {
				_ = writeError(0, err.Error())
			}
			return
		}
		var req bridgeRequest
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			if writeError(0, "invalid bridge request: "+err.Error()) != nil {
				return
			}
			continue
		}
		if req.ID < 0 {
			if writeError(req.ID, "request id must not be negative") != nil {
				return
			}
			continue
		}
		if req.Op != "target_read" {
			if writeError(req.ID, fmt.Sprintf("unsupported bridge operation %q", req.Op)) != nil {
				return
			}
			continue
		}
		if req.Command == "" {
			if writeError(req.ID, "target_read command is required") != nil {
				return
			}
			continue
		}
		if count >= BridgeMaxRequests {
			if writeError(req.ID, "target_read request limit exceeded") != nil {
				return
			}
			continue
		}
		now := time.Now()
		cutoff := now.Add(-BridgeRateWindow)
		kept := recent[:0]
		for _, ts := range recent {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		recent = kept
		if len(recent) >= BridgeRateLimit {
			if writeError(req.ID, "target_read rate limit exceeded") != nil {
				return
			}
			continue
		}
		count++
		recent = append(recent, now)
		if handler == nil {
			if writeError(req.ID, "target_read is not available") != nil {
				return
			}
			continue
		}
		res, err := handler(ctx, req.Command)
		if err != nil {
			if writeError(req.ID, err.Error()) != nil {
				return
			}
			continue
		}
		if err := writeResponse(bridgeResponse{
			ID:        req.ID,
			ExitCode:  res.ExitCode,
			Stdout:    string(res.Stdout),
			Stderr:    string(res.Stderr),
			Truncated: res.Truncated,
			TimedOut:  res.TimedOut,
		}); err != nil {
			return
		}
	}
}

func readBridgeLine(reader *bufio.Reader, limit int) ([]byte, error) {
	line := make([]byte, 0, 256)
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > limit+1 {
			return nil, errBridgeLineTooLarge
		}
		line = append(line, fragment...)
		if err == nil {
			return bytes.TrimSuffix(line, []byte("\n")), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
}
