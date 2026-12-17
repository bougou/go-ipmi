//go:build windows

package open

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-ole/go-ole"
)

func TestWMICommandTimeout(t *testing.T) {
	// With no worker, an unbuffered queue blocks on enqueue. A buffered
	// queue accepts the command but never sends a reply.
	for _, tc := range []struct {
		name     string
		capacity int
	}{
		{"enqueue", 0},
		{"reply", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &WindowsConn{instance: &ole.IDispatch{}, reqCh: make(chan *workReq, tc.capacity)}
			_, err := conn.SendCommand(context.Background(), &Request{}, 20*time.Millisecond)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected request timeout, got %v", err)
			}
			if len(conn.reqCh) != tc.capacity {
				t.Fatalf("queued %d commands, want %d", len(conn.reqCh), tc.capacity)
			}
		})
	}
}

func TestPowerShellCommandContext(t *testing.T) {
	conn := &PowerShellConn{}
	_, err := conn.SendCommand(context.Background(), &Request{}, -time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected request timeout, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = conn.SendCommand(ctx, &Request{}, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected caller cancellation, got %v", err)
	}
}
