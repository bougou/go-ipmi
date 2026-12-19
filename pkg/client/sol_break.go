package client

import (
	"context"
	"fmt"
)

// SOLBreak asks the BMC to assert a serial break on the host console (IPMI
// v2.0 Table 15-2, Generate BREAK). A [Client.SOLStream] or [Client.SOLActivate]
// session must be running.
//
// The session sends the break in its own packet sequence, so the break cannot
// race console input. SOLBreak does not order the break against input that the
// session has read but not yet sent.
//
// SOLBreak returns nil when the BMC accepts the packet. That does not confirm
// what the host did with the break. It returns an error when the BMC refuses
// the packet or ctx ends first. It returns [ErrNoSOLStream] when no session is
// running or the session ends first.
//
// The session calls the output writer on its own goroutine. A writer that calls
// SOLBreak blocks the session and waits for it.
func (c *Client) SOLBreak(ctx context.Context) error {
	c.lock()
	stream := c.activeSOLStream
	c.unlock()
	if stream == nil {
		return ErrNoSOLStream
	}
	return stream.requestBreak(ctx)
}

// solBreakRequest is a break handed to the run loop. The loop sends the
// result on reply.
type solBreakRequest struct {
	ctx   context.Context
	reply chan error
}

// requestBreak hands a break to the run loop and waits for the result.
func (s *solStream) requestBreak(ctx context.Context) error {
	req := solBreakRequest{ctx: ctx, reply: make(chan error, 1)}
	select {
	case s.breakCh <- req:
		// The loop always replies to a request it has received.
		return <-req.reply
	case <-s.done:
		return ErrNoSOLStream
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sendBreak sends one Generate BREAK packet and checks the BMC's reply. It
// runs only on the stream's run loop.
func (s *solStream) sendBreak(ctx context.Context) error {
	res, err := s.exchangePacket(ctx, nil, solControlGenerateBreak)
	if err != nil {
		return fmt.Errorf("send SOL break: %w", err)
	}
	if res.NACK {
		return fmt.Errorf("BMC refused SOL break (status %#02x)", res.ControlByte)
	}
	return nil
}
