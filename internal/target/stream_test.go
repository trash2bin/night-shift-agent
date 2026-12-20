// stream_test.go: target.Streamer для SSH и scripted-фейка: потоки, код возврата, таймаут.
package target

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSSHStreamPipesStdinStdoutStderr(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	res, err := client.Stream(context.Background(),
		Command{Argv: []string{"sh", "-c", "cat; printf err >&2; exit 3"}},
		strings.NewReader("hello\n"), &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || stdout.String() != "hello\n" || stderr.String() != "err" {
		t.Fatalf("stream res=%+v stdout=%q stderr=%q", res, stdout.String(), stderr.String())
	}
}

func TestSSHStreamTimeoutAndContext(t *testing.T) {
	h := newSSHHarness(t)
	client, err := NewSSH(h.opts(1024))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	res, err := client.Stream(ctx, Command{Argv: []string{"sh", "-c", "sleep 5"}}, nil, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("timeout stream err = %v", err)
	}
	if !res.TimedOut || res.ExitCode != TimeoutExitCode {
		t.Fatalf("timeout stream = %+v", res)
	}
	if _, err := client.Stream(context.Background(), Command{}, nil, nil, nil); err == nil {
		t.Fatal("empty stream argv accepted")
	}
}

func TestScriptedStreamFake(t *testing.T) {
	stub := NewScripted([]ScriptedEntry{{
		Argv:   []string{"cat"},
		Result: Result{ExitCode: 2, Stdout: []byte("out"), Stderr: []byte("err")},
	}})
	var stdout, stderr bytes.Buffer
	res, err := stub.Stream(context.Background(), Command{Argv: []string{"cat"}}, strings.NewReader("in"), &stdout, &stderr)
	if err != nil || res.ExitCode != 2 || stdout.String() != "out" || stderr.String() != "err" {
		t.Fatalf("scripted stream = %+v err=%v out=%q err=%q", res, err, stdout.String(), stderr.String())
	}
	if len(stub.StreamCalls()) != 1 || string(stub.Calls()[0].Stdin) != "in" {
		t.Fatalf("stream calls = %+v", stub.Calls())
	}
	if _, err := stub.Stream(context.Background(), Command{Argv: []string{"missing"}}, nil, nil, nil); !errors.Is(err, ErrScriptedMiss) {
		t.Fatalf("missing scripted stream error = %v", err)
	}
	streamErr := errors.New("stream broke")
	stub.SetStreamFunc(func(context.Context, Command, io.Reader, io.Writer, io.Writer) (Result, error) {
		return Result{}, streamErr
	})
	if _, err := stub.Stream(context.Background(), Command{Argv: []string{"cat"}}, nil, nil, nil); !errors.Is(err, streamErr) {
		t.Fatalf("custom stream error = %v", err)
	}
}
