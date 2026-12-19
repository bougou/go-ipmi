package client

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bougou/go-ipmi/pkg/bmc"
	"github.com/bougou/go-ipmi/pkg/command/transport"
	"github.com/bougou/go-ipmi/pkg/hal/mock"
	"github.com/bougou/go-ipmi/pkg/protocol"
	"github.com/bougou/go-ipmi/pkg/types"
)

type breakConsole struct {
	*mock.FakeConsoleConn
	wrote     chan struct{}
	breakSeen chan struct{}
	writeOnce sync.Once
	breakOnce sync.Once
	mu        sync.RWMutex
	tx        []byte
	breaks    int
}

func newBreakConsole() *breakConsole {
	return &breakConsole{
		FakeConsoleConn: &mock.FakeConsoleConn{},
		wrote:           make(chan struct{}),
		breakSeen:       make(chan struct{}),
	}
}

func (f *breakConsole) Write(p []byte) (int, error) {
	n, err := f.FakeConsoleConn.Write(p)
	f.mu.Lock()
	f.tx = append(f.tx, p[:n]...)
	f.mu.Unlock()
	f.writeOnce.Do(func() { close(f.wrote) })
	return n, err
}

func (f *breakConsole) SendBreak(ctx context.Context) error {
	err := f.FakeConsoleConn.SendBreak(ctx)
	f.mu.Lock()
	f.breaks++
	f.mu.Unlock()
	f.breakOnce.Do(func() { close(f.breakSeen) })
	return err
}

func (f *breakConsole) snapshot() (string, int) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return string(f.tx), f.breaks
}

func startBreakStream(t *testing.T, c *Client) (*io.PipeWriter, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if _, err := c.ActivatePayload(ctx, &transport.ActivatePayloadRequest{
		PayloadType: types.PayloadTypeSOL, PayloadInstance: 1,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = c.DeactivatePayload(context.Background(), &transport.DeactivatePayloadRequest{
			PayloadType: types.PayloadTypeSOL, PayloadInstance: 1,
		})
	})
	inR, inW := io.Pipe()
	t.Cleanup(func() { _ = inW.Close() })
	solErr := make(chan error, 1)
	go func() { solErr <- c.SOLStream(ctx, inR, &lockedBuffer{}) }()
	waitForCondition(t, "SOL stream registration", func() bool {
		c.lock()
		defer c.unlock()
		return c.activeSOLStream != nil
	})
	return inW, solErr
}

func waitBreakStream(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("SOL stream: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SOL stream did not end")
	}
}

func TestSOLBreak(t *testing.T) {
	fake := newBreakConsole()
	c, _ := newSOLTestServerWithConsole(t, &mock.Console{Conn: fake})
	if err := c.SOLBreak(context.Background()); !errors.Is(err, ErrNoSOLStream) {
		t.Fatalf("break without an active stream: %v", err)
	}
	inW, solErr := startBreakStream(t, c)
	if _, err := inW.Write([]byte("cmd\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fake.wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("console input was not accepted")
	}
	if err := c.SOLBreak(context.Background()); err != nil {
		t.Fatalf("first SOLBreak: %v", err)
	}
	if err := c.SOLBreak(context.Background()); err != nil {
		t.Fatalf("second SOLBreak: %v", err)
	}
	select {
	case <-fake.breakSeen:
	default:
		t.Fatal("BMC did not forward the break to the console")
	}
	if err := inW.Close(); err != nil {
		t.Fatal(err)
	}
	waitBreakStream(t, solErr)
	tx, breaks := fake.snapshot()
	if tx != "cmd\r" {
		t.Errorf("input %q", tx)
	}
	if breaks != 2 {
		t.Errorf("breaks = %d, want 2", breaks)
	}
	if err := c.SOLBreak(context.Background()); !errors.Is(err, ErrNoSOLStream) {
		t.Errorf("break after stream shutdown: %v", err)
	}
}

func TestSOLBreakRefused(t *testing.T) {
	fake := &mock.FakeConsoleConn{}
	c, b := newSOLTestServerWithConsole(t, &mock.Console{Conn: fake})
	b.SOL.SetReconnectPolicy(nil)
	inW, solErr := startBreakStream(t, c)

	// A failed console marks the SOL instance broken. Keep reconnection
	// disabled so the BMC must NACK the break instead of recovering first.
	fake.SetReadErr(errors.New("console died"))
	waitForCondition(t, "failed console cleanup", fake.IsClosed)
	if err := c.SOLBreak(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "BMC refused SOL break") {
		t.Fatalf("SOLBreak = %v, want BMC refusal", err)
	}
	if n := fake.BreakCount(); n != 0 {
		t.Errorf("breaks = %d, want 0", n)
	}
	_ = inW.Close()
	waitBreakStream(t, solErr)
}

func TestRequestBreakReplyAfterStreamDone(t *testing.T) {
	stream := &solStream{breakCh: make(chan solBreakRequest), done: make(chan struct{})}
	want := errors.New("exchange result")
	go func() {
		req := <-stream.breakCh
		close(stream.done)
		req.reply <- want
	}()
	if err := stream.requestBreak(context.Background()); !errors.Is(err, want) {
		t.Fatalf("requestBreak = %v, want exchange result", err)
	}
}

func TestRequestBreakAfterStreamDone(t *testing.T) {
	stream := &solStream{breakCh: make(chan solBreakRequest), done: make(chan struct{})}
	close(stream.done)
	if err := stream.requestBreak(context.Background()); !errors.Is(err, ErrNoSOLStream) {
		t.Fatalf("requestBreak = %v, want ErrNoSOLStream", err)
	}
}

type blockBreakDialer struct {
	started chan struct{}
	release chan struct{}
}

func (d *blockBreakDialer) Dial(string, string) (net.Conn, error) {
	close(d.started)
	<-d.release
	return nil, errors.New("dial refused")
}

func TestSOLBreakRegistrationFailureReleasesWaiter(t *testing.T) {
	c, err := NewClient("127.0.0.1", 623, "ADMIN", "ADMIN")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.udpClient.Close() })
	dialer := &blockBreakDialer{started: make(chan struct{}), release: make(chan struct{})}
	c.udpClient.SetProxy(dialer)
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- c.runSOLStream(context.Background(), nil, io.Discard, nil)
	}()
	select {
	case <-dialer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("stream registration did not reach the dialer")
	}
	c.lock()
	stream := c.activeSOLStream
	c.unlock()
	if stream == nil {
		t.Fatal("stream was not published before receive-loop setup")
	}
	breakErr := make(chan error, 1)
	go func() { breakErr <- stream.requestBreak(context.Background()) }()
	close(dialer.release)
	select {
	case err := <-streamErr:
		if err == nil || !strings.Contains(err.Error(), "start SOL receive loop") {
			t.Fatalf("runSOLStream = %v, want receive-loop error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream registration did not fail")
	}
	select {
	case err := <-breakErr:
		if !errors.Is(err, ErrNoSOLStream) {
			t.Fatalf("requestBreak = %v, want ErrNoSOLStream", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("registration failure left a break request waiting")
	}
}

func TestSOLBreakContextCanceled(t *testing.T) {
	fake := newBreakConsole()
	c, _ := newSOLTestServerWithConsole(t, &mock.Console{Conn: fake})
	inW, solErr := startBreakStream(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.SOLBreak(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("SOLBreak = %v", err)
	}
	_ = inW.Close()
	waitBreakStream(t, solErr)
	if _, breaks := fake.snapshot(); breaks != 0 {
		t.Errorf("breaks = %d, want 0", breaks)
	}
}

func TestSOLBreakPacketTimeout(t *testing.T) {
	var breakPackets atomic.Int32
	c, _, _ := newSOLTestRig(t, func(p []byte) bool {
		if len(p) < 16 || p[0] != types.RmcpVersion || p[4] != byte(types.AuthTypeRMCPPlus) {
			return false
		}
		_, _, payloadType, flags, payload, ok := protocol.ParseRMCPPlusHeader(p)
		if !ok || types.PayloadType(payloadType) != types.PayloadTypeSOL ||
			flags&types.PayloadFlagEncrypted != 0 || len(payload) < 4 {
			return false
		}
		if payload[3]&solControlGenerateBreak != 0 {
			breakPackets.Add(1)
			return true
		}
		return false
	}, func(c *Client) {
		c.session.v20.customSuiteIDs = []types.CipherSuiteID{types.CipherSuiteID2}
	}, bmc.WithCipherSuites([]types.CipherSuiteID{
		types.CipherSuiteID2, types.CipherSuiteID3, types.CipherSuiteID17,
	}))
	inW, solErr := startBreakStream(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := c.SOLBreak(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SOLBreak = %v", err)
	}
	_ = inW.Close()
	waitBreakStream(t, solErr)
	if n := breakPackets.Load(); n != 1 {
		t.Errorf("dropped break packets = %d, want 1", n)
	}
}
