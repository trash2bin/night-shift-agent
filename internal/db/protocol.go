// protocol.go: пошаговый stdin/stdout-протокол psql через маркеры для интерактивной транзакции.
package db

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// protocolPump реализует io.Reader для stdin psql и io.Writer для его stdout с маркерами шагов.
type protocolPump struct {
	mu          sync.Mutex
	cond        *sync.Cond
	queue       []byte
	closed      bool
	nonce       string
	nextStep    int
	currentStep int
	collecting  bool
	lines       []string
	lineBuf     bytes.Buffer
	handler     func(step int, lines []string)
}

func newProtocolPump(nonce string) *protocolPump {
	p := &protocolPump{nonce: nonce}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *protocolPump) markers(step int) (string, string) {
	prefix := "__AGENT_" + p.nonce + "_" + strconv.Itoa(step) + "__"
	return "B" + prefix, "E" + prefix
}

// send ставит в очередь stdin маркеры и SQL-шаг и возвращает его номер.
func (p *protocolPump) send(sql string) int {
	p.mu.Lock()
	step := p.nextStep
	p.nextStep++
	p.currentStep = step
	begin, end := p.markers(step)
	if sql != "" && !strings.HasSuffix(sql, "\n") {
		sql += "\n"
	}
	chunk := fmt.Sprintf("\\echo %s\n%s\\echo %s\n", begin, sql, end)
	p.queue = append(p.queue, []byte(chunk)...)
	p.collecting = false
	p.lines = nil
	p.cond.Broadcast()
	p.mu.Unlock()
	return step
}

func (p *protocolPump) closeInput() {
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
}

func (p *protocolPump) abort() {
	p.mu.Lock()
	p.closed = true
	p.queue = nil
	p.cond.Broadcast()
	p.mu.Unlock()
}

func (p *protocolPump) Read(dst []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.queue) == 0 && !p.closed {
		p.cond.Wait()
	}
	if len(p.queue) == 0 {
		return 0, io.EOF
	}
	n := copy(dst, p.queue)
	p.queue = p.queue[n:]
	return n, nil
}

func (p *protocolPump) Write(data []byte) (int, error) {
	p.mu.Lock()
	p.lineBuf.Write(data)
	var events []struct {
		step  int
		lines []string
	}
	begin, end := p.markers(p.currentStep)
	for {
		line, err := p.lineBuf.ReadString('\n')
		if err != nil {
			break
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == begin {
			p.collecting = true
			p.lines = nil
			continue
		}
		if line == end {
			if p.collecting {
				events = append(events, struct {
					step  int
					lines []string
				}{p.currentStep, append([]string(nil), p.lines...)})
			}
			p.collecting = false
			p.lines = nil
			continue
		}
		if p.collecting {
			p.lines = append(p.lines, line)
		}
	}
	handler := p.handler
	p.mu.Unlock()
	for _, ev := range events {
		if handler != nil {
			handler(ev.step, ev.lines)
		}
	}
	return len(data), nil
}
