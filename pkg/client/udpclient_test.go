package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

var udpExchanges = map[string]func(*UDPClient, context.Context, io.Reader) ([]byte, error){
	"Exchange": (*UDPClient).Exchange,
	"ExchangeUntilMatch": func(c *UDPClient, ctx context.Context, r io.Reader) ([]byte, error) {
		return c.ExchangeUntilMatch(ctx, r, func(b []byte) (bool, error) { return string(b) == "reply", nil })
	},
}

func newUDPTestPeer(t *testing.T) (*UDPClient, <-chan string) {
	t.Helper()
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1024)
		for {
			n, addr, err := peer.ReadFromUDP(buf)
			if err != nil {
				return
			}
			received <- string(buf[:n])
			if string(buf[:n]) == "reply" {
				_, _ = peer.WriteToUDP(buf[:n], addr)
			}
		}
	}()
	t.Cleanup(func() { _ = peer.Close(); <-done })
	addr := peer.LocalAddr().(*net.UDPAddr)
	c := NewUDPClient(addr.IP.String(), addr.Port).SetTimeout(time.Second)
	t.Cleanup(func() { _ = c.Close() })
	return c, received
}

func awaitUDPResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(250 * time.Millisecond):
		t.Fatal("operation did not stop promptly")
		return nil
	}
}

func TestUDPExchangeCancellationAndReuse(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			c, received := newUDPTestPeer(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := exchange(c, ctx, strings.NewReader("hold")); done <- err }()
			<-received
			queuedCtx, queuedCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer queuedCancel()
			queued := make(chan error, 1)
			go func() { _, err := exchange(c, queuedCtx, strings.NewReader("queued")); queued <- err }()
			if err := awaitUDPResult(t, queued); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("queued error: %v", err)
			}
			cancel()
			if err := awaitUDPResult(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel error: %v", err)
			}
			reuseCtx, reuseCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer reuseCancel()
			data, err := exchange(c, reuseCtx, strings.NewReader("reply"))
			if err != nil || string(data) != "reply" {
				t.Fatalf("reuse: %q, %v", data, err)
			}
			if got := <-received; got != "reply" {
				t.Fatalf("canceled queued call wrote %q", got)
			}
		})
	}
}

func TestUDPExchangeCloseInterruptsRead(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			c, received := newUDPTestPeer(t)
			done := make(chan error, 1)
			go func() { _, err := exchange(c, context.Background(), strings.NewReader("hold")); done <- err }()
			<-received
			closed := make(chan error, 1)
			go func() { closed <- c.Close() }()
			if err := awaitUDPResult(t, closed); err != nil {
				t.Fatal(err)
			}
			if err := awaitUDPResult(t, done); err == nil {
				t.Fatal("exchange succeeded after close")
			}
			for range 2 {
				data, err := exchange(c, context.Background(), strings.NewReader("reply"))
				if err != nil || string(data) != "reply" {
					t.Fatalf("reuse after close: %q, %v", data, err)
				}
			}
		})
	}
}

type writeSignalConn struct {
	net.Conn
	started chan struct{}
}

func (c *writeSignalConn) Write(b []byte) (int, error) { close(c.started); return c.Conn.Write(b) }
func TestUDPExchangeCancelBlockedWrite(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			started := make(chan struct{})
			c := NewUDPClient("unused", 623)
			c.conn = &writeSignalConn{conn, started}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := exchange(c, ctx, strings.NewReader("request")); done <- err }()
			<-started
			cancel()
			if err := awaitUDPResult(t, done); !errors.Is(err, context.Canceled) {
				t.Fatalf("error: %v", err)
			}
			closed := make(chan error, 1)
			go func() { closed <- c.Close() }()
			if err := awaitUDPResult(t, closed); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type delayedUDPDialer struct {
	started, release chan struct{}
	conn             net.Conn
}

func (d *delayedUDPDialer) Dial(string, string) (net.Conn, error) {
	close(d.started)
	<-d.release
	return d.conn, nil
}
func TestUDPExchangeCancelLegacyDial(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	dialer := &delayedUDPDialer{make(chan struct{}), make(chan struct{}), conn}
	c := NewUDPClient("unused", 623).SetProxy(dialer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Exchange(ctx, strings.NewReader("request")); done <- err }()
	<-dialer.started
	t.Cleanup(func() {
		select {
		case <-dialer.release:
		default:
			close(dialer.release)
		}
	})
	cancel()
	if err := awaitUDPResult(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("error: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	if err := awaitUDPResult(t, closed); err != nil {
		t.Fatal(err)
	}
	close(dialer.release)
	_ = peer.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("late dial connection not closed: %v", err)
	}
}

type contextUDPDialer struct{ started chan struct{} }

func (d *contextUDPDialer) Dial(string, string) (net.Conn, error) {
	return nil, errors.New("legacy Dial used")
}
func (d *contextUDPDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	close(d.started)
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestUDPExchangeCloseInterruptsDial(t *testing.T) {
	d := &contextUDPDialer{make(chan struct{})}
	c := NewUDPClient("unused", 623).SetProxy(d)
	done := make(chan error, 1)
	go func() { _, err := c.Exchange(context.Background(), strings.NewReader("request")); done <- err }()
	<-d.started
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := awaitUDPResult(t, done); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("close during dial: %v", err)
	}
}

func TestUDPExchangeUntilMatchOverallDeadline(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	c := NewUDPClient("unused", 623).SetTimeout(60 * time.Millisecond)
	c.conn = conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 128)
		if _, err := peer.Read(buf); err != nil {
			return
		}
		for {
			if _, err := peer.Write([]byte("unrelated")); err != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	defer func() { _ = peer.Close(); <-done }()
	started := time.Now()
	_, err := c.ExchangeUntilMatch(context.Background(), strings.NewReader("request"), func([]byte) (bool, error) { return false, nil })
	if !errors.Is(err, errNoDatagramMatched) {
		t.Fatalf("error: %v", err)
	}
	if time.Since(started) > 250*time.Millisecond {
		t.Fatal("rejected datagrams extended the deadline")
	}
}

type delayedDeadlineConn struct {
	net.Conn
	entered, release chan struct{}
}

func (c *delayedDeadlineConn) SetDeadline(d time.Time) error {
	err := c.Conn.SetDeadline(d)
	if !d.After(time.Now()) {
		close(c.entered)
		<-c.release
	}
	return err
}
func TestUDPExchangeJoinsCancellationCallback(t *testing.T) {
	c, received := newUDPTestPeer(t)
	addr := net.JoinHostPort(c.Host, fmt.Sprint(c.Port))
	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &delayedDeadlineConn{conn, make(chan struct{}), make(chan struct{})}
	defer func() {
		select {
		case <-wrapped.release:
		default:
			close(wrapped.release)
		}
	}()
	c.conn = wrapped
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Exchange(ctx, strings.NewReader("hold")); done <- err }()
	<-received
	cancel()
	<-wrapped.entered
	select {
	case err := <-done:
		t.Fatalf("exchange returned before its deadline callback: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(wrapped.release)
	if err := awaitUDPResult(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.Exchange(context.Background(), strings.NewReader("reply")); err != nil {
		t.Fatalf("next exchange: %v", err)
	}
}

func TestUDPExchangePreservesCancellationCause(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			for _, deadline := range []bool{false, true} {
				t.Run(fmt.Sprint(deadline), func(t *testing.T) {
					c, received := newUDPTestPeer(t)
					cause := errors.New("caller stopped polling")
					var ctx context.Context
					var cancel func()
					want := context.Canceled
					if deadline {
						ctx, cancel = context.WithTimeoutCause(context.Background(), 60*time.Millisecond, cause)
						want = context.DeadlineExceeded
					} else {
						var cancelCause context.CancelCauseFunc
						ctx, cancelCause = context.WithCancelCause(context.Background())
						cancel = func() { cancelCause(cause) }
					}
					defer cancel()
					done := make(chan error, 1)
					go func() { _, err := exchange(c, ctx, strings.NewReader("hold")); done <- err }()
					<-received
					if !deadline {
						cancel()
					}
					err := awaitUDPResult(t, done)
					if !errors.Is(err, want) {
						t.Fatalf("error = %v, want identity %v", err, want)
					}
				})
			}
		})
	}
}

func TestUDPExchangeUntilMatchCancellationIsNotReadTimeout(t *testing.T) {
	c, received := newUDPTestPeer(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() {
		_, err := c.ExchangeUntilMatch(ctx, strings.NewReader("hold"), func([]byte) (bool, error) { return true, nil })
		done <- err
	}()
	<-received
	cancel(&net.DNSError{Err: "caller canceled after another timeout", IsTimeout: true})
	if err := awaitUDPResult(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation misclassified as read timeout: %v", err)
	}
}

// queuedContext pauses an exchange when it first evaluates Done: after it
// captured the connection generation, before it can take the exchange slot.
type queuedContext struct {
	context.Context
	once             sync.Once
	waiting, release chan struct{}
}

func (c *queuedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting); <-c.release })
	return c.Context.Done()
}

func TestUDPCloseInvalidatesQueuedExchange(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			c, received := newUDPTestPeer(t)
			active := make(chan error, 1)
			go func() { _, err := exchange(c, context.Background(), strings.NewReader("hold")); active <- err }()
			<-received
			ctx := &queuedContext{Context: context.Background(), waiting: make(chan struct{}), release: make(chan struct{})}
			queued := make(chan error, 1)
			go func() { _, err := exchange(c, ctx, strings.NewReader("queued")); queued <- err }()
			waitLANSignal(t, ctx.waiting)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			if err := awaitUDPResult(t, active); err == nil {
				t.Fatal("active exchange succeeded after Close")
			}
			// A later exchange reopens the socket before the invalidated call takes
			// the slot, so only the generation check can reject it.
			data, err := exchange(c, context.Background(), strings.NewReader("reply"))
			if err != nil || string(data) != "reply" {
				t.Fatalf("reuse after Close: %q, %v", data, err)
			}
			if got := <-received; got != "reply" {
				t.Fatalf("peer received %q", got)
			}
			close(ctx.release)
			if err := awaitUDPResult(t, queued); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("queued exchange after Close: %v", err)
			}
			select {
			case got := <-received:
				t.Fatalf("invalidated queued exchange wrote %q", got)
			default:
			}
		})
	}
}

func TestUDPExchangeSlotCancellationPreservesCause(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			c, received := newUDPTestPeer(t)
			cause := errors.New("caller stopped polling")
			// Canceled before the call: the slot select may take either ready case,
			// so repeat to cover the wait and post-acquire checks.
			for range 20 {
				ctx, cancel := context.WithCancelCause(context.Background())
				cancel(cause)
				if _, err := exchange(c, ctx, strings.NewReader("unused")); !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
					t.Fatalf("canceled before start: %v", err)
				}
			}
			active := make(chan error, 1)
			go func() { _, err := exchange(c, context.Background(), strings.NewReader("hold")); active <- err }()
			<-received
			ctx, cancel := context.WithCancelCause(context.Background())
			queued := make(chan error, 1)
			go func() { _, err := exchange(c, ctx, strings.NewReader("queued")); queued <- err }()
			cancel(cause)
			if err := awaitUDPResult(t, queued); !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
				t.Fatalf("canceled while queued: %v", err)
			}
			_ = c.Close()
			_ = awaitUDPResult(t, active)
		})
	}
}

// timerlessDeadlineContext has a deadline but never becomes done, like a
// context whose timer has not fired yet when the socket deadline does.
type timerlessDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c timerlessDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestUDPExchangeSocketDeadlineBeforeContextTimer(t *testing.T) {
	for name, exchange := range udpExchanges {
		t.Run(name, func(t *testing.T) {
			c, received := newUDPTestPeer(t)
			if _, err := exchange(c, context.Background(), strings.NewReader("reply")); err != nil {
				t.Fatal(err)
			}
			<-received
			ctx := timerlessDeadlineContext{context.Background(), time.Now().Add(30 * time.Millisecond)}
			if _, err := exchange(c, ctx, strings.NewReader("hold")); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("socket deadline at caller deadline: %v", err)
			}
		})
	}
}

func TestUDPStopRecvLoopUnderSteadyTraffic(t *testing.T) {
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	addr := peer.LocalAddr().(*net.UDPAddr)
	c := NewUDPClient(addr.IP.String(), addr.Port).SetTimeout(time.Second)
	defer c.Close()

	got := make(chan struct{}, 1)
	if err := c.StartRecvLoop(context.Background(), func([]byte) {
		select {
		case got <- struct{}{}:
		default:
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Learn the client address from one datagram, then send to it more
	// often than the receive loop's read tick.
	if _, err := c.Exchange(context.Background(), strings.NewReader("hello")); err == nil {
		t.Fatal("Exchange got a reply from a silent peer")
	}
	buf := make([]byte, 64)
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	_, client, err := peer.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	stopFlood := make(chan struct{})
	flooded := make(chan struct{})
	go func() {
		defer close(flooded)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopFlood:
				return
			case <-tick.C:
				_, _ = peer.WriteToUDP([]byte("push"), client)
			}
		}
	}()
	defer func() { close(stopFlood); <-flooded }()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("receive loop got no datagram")
	}

	stopped := make(chan error, 1)
	go func() { c.StopRecvLoop(); stopped <- nil }()
	_ = awaitUDPResult(t, stopped)
}
