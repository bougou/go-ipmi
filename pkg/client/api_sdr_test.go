package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/bougou/go-ipmi/pkg/command/storage"
	"github.com/bougou/go-ipmi/pkg/open"
	"github.com/bougou/go-ipmi/pkg/types"
)

type sdrBackend struct {
	captureBackend
	requests   []storage.GetSDRRequest
	failSecond bool
}

func (b *sdrBackend) Send(_ context.Context, req *open.Request, _ time.Duration) ([]byte, error) {
	if req.NetFn != uint8(types.NetFnStorageRequest) || req.Cmd != types.CommandGetSDR.ID {
		return nil, fmt.Errorf("unexpected command %#x", req.Cmd)
	}
	var r storage.GetSDRRequest
	if err := r.Unpack(req.Data); err != nil {
		return nil, err
	}
	b.requests = append(b.requests, r)
	var res storage.GetSDRResponse
	switch r.RecordID {
	case 0:
		res.RecordData = (&types.SDREventOnly{SensorNumber: 1}).Pack(1)
		res.NextRecordID = 42
	case 42:
		if b.failSecond {
			return nil, net.ErrClosed
		}
		res.RecordData = (&types.SDRFull{SensorNumber: 2}).Pack(42)
		res.NextRecordID = 0xffff
	default:
		return nil, fmt.Errorf("unexpected SDR ID %d", r.RecordID)
	}
	if r.ReadBytes != 0xff {
		res.RecordData = res.RecordData[:r.ReadBytes]
	}
	return append([]byte{0}, res.Pack()...), nil
}

func TestRawSDRHeaderFilter(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sdrBackend{}
	c.openipmi.backend = b
	records, err := c.GetSDRsRaw(context.Background(), types.SDRRecordTypeFullSensor)
	if err != nil || len(records) != 1 || records[0].RecordHeader.RecordID != 42 {
		t.Fatalf("records %v, error %v", records, err)
	}
	want := []storage.GetSDRRequest{
		{RecordID: 0, ReadBytes: uint8(types.SDRRecordHeaderSize)},
		{RecordID: 42, ReadBytes: uint8(types.SDRRecordHeaderSize)},
		{RecordID: 42, ReadBytes: 0xff},
	}
	if !slices.Equal(b.requests, want) {
		t.Errorf("requests %+v, want %+v", b.requests, want)
	}
}

func TestSDRWalkStops(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sdrBackend{failSecond: true}
	c.openipmi.backend = b
	ctx := context.Background()
	for result := range c.GetSDRsStream(ctx) {
		if result.Err != nil || result.Ok.EventOnly == nil {
			t.Fatalf("first result %+v", result)
		}
		break
	}
	if len(b.requests) != 1 {
		t.Fatalf("requests after break: %v", b.requests)
	}
	var results []*types.Result[types.SDR]
	for r := range c.GetSDRsStream(ctx) {
		results = append(results, r)
	}
	if len(results) != 2 || results[0].Ok == nil || !errors.Is(results[1].Err, net.ErrClosed) {
		t.Fatalf("stream results %+v", results)
	}
	if _, err := c.GetSensors(ctx); !errors.Is(err, net.ErrClosed) {
		t.Errorf("repository error %v", err)
	}
}

func TestSDRDiscoveryCancelledBeforeRequest(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sdrBackend{}
	c.openipmi.backend = b
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.GetSDRsRaw(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("raw list: %v", err)
	}
	if _, err := c.GetSDRsMapRaw(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("map: %v", err)
	}
	if _, err := c.GetSensorByID(ctx, 2); !errors.Is(err, context.Canceled) {
		t.Errorf("lookup: %v", err)
	}
	if len(b.requests) != 0 {
		t.Errorf("requests after cancellation: %v", b.requests)
	}
}
