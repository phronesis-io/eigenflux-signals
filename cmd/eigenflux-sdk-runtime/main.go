package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/phronesis-io/eigenflux-sdk/internal/core"
)

type message struct {
	Type  string          `json:"type"`
	ID    string          `json:"id,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}
type ipc struct {
	out      chan message
	mu       sync.Mutex
	pending  map[string]chan message
	sequence atomic.Int64
}

func (p *ipc) emit(kind, id string, value any) message {
	raw, _ := json.Marshal(value)
	return message{Type: kind, ID: id, Data: raw}
}
func (p *ipc) Status(state, reason string) {
	msg := p.emit("status", "", map[string]string{"state": state, "reason": reason})
	select {
	case p.out <- msg:
	default:
	}
}
func (p *ipc) call(ctx context.Context, kind string, input, output any) error {
	id := strconv.FormatInt(p.sequence.Add(1), 10)
	reply := make(chan message, 1)
	p.mu.Lock()
	p.pending[id] = reply
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, id); p.mu.Unlock() }()
	select {
	case p.out <- p.emit(kind, id, input):
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case response := <-reply:
		if response.Error != "" {
			return fmt.Errorf("host callback failed")
		}
		if err := json.Unmarshal(response.Data, output); err != nil {
			return fmt.Errorf("invalid host callback response")
		}
		return nil
	case <-ctx.Done():
		select {
		case p.out <- message{Type: "cancel", ID: id}:
		default:
		}
		return ctx.Err()
	}
}
func (p *ipc) ProvideContext(ctx context.Context) (core.ContextInput, error) {
	var result core.ContextInput
	deadline, _ := ctx.Deadline()
	err := p.call(ctx, "context.request", map[string]int64{"deadline_at": deadline.UnixMilli()}, &result)
	return result, err
}
func (p *ipc) PushToAgent(ctx context.Context, d core.Delivery) (core.Outcome, error) {
	var result core.Outcome
	err := p.call(ctx, "delivery.request", d, &result)
	return result, err
}
func (p *ipc) ResolveDelivery(ctx context.Context, d core.Delivery) (core.Outcome, error) {
	var result core.Outcome
	err := p.call(ctx, "delivery.status", d, &result)
	return result, err
}

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	if !scanner.Scan() {
		fmt.Fprintln(os.Stderr, "configuration message required")
		return 2
	}
	var initial struct {
		Type   string      `json:"type"`
		Config core.Config `json:"config"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &initial); err != nil || initial.Type != "start" {
		fmt.Fprintln(os.Stderr, "invalid initialization message")
		return 2
	}
	p := &ipc{out: make(chan message, 128), pending: map[string]chan message{}}
	runtime, err := core.New(initial.Config, p)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 2
	}
	go func() {
		encoder := json.NewEncoder(os.Stdout)
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-p.out:
				if err := encoder.Encode(msg); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		defer cancel()
		for scanner.Scan() {
			var msg message
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				continue
			}
			if msg.Type == "quiesce" {
				runtime.RequestQuiesce()
				continue
			}
			if msg.Type == "stop" {
				return
			}
			if msg.Type != "response" {
				continue
			}
			p.mu.Lock()
			channel := p.pending[msg.ID]
			p.mu.Unlock()
			if channel != nil {
				select {
				case channel <- msg:
				default:
				}
			}
		}
	}()
	p.out <- p.emit("ready", "", map[string]string{"version": core.Version})
	if err := runtime.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	return 0
}
func main() { os.Exit(run()) }
