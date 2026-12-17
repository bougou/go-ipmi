package client

import (
	"context"
	"errors"
	"testing"

	"github.com/bougou/go-ipmi/pkg/types"
)

func TestGetSensorReadingConvertedReusesMetadataWithIndependentFactors(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sensorBackend{reading: []byte{0, 48, 0xc0}, factors: []byte{0, 0, 2, 0, 0, 0, 0, 0}}
	c.openipmi.backend = b
	sdr := nonlinearSDR()
	sdr.Full.GeneratorID = 0x022c
	meta, err := sdr.SensorMeta()
	if err != nil {
		t.Fatal(err)
	}
	first, err := c.GetSensorReadingConverted(context.Background(), meta)
	if err != nil {
		t.Fatal(err)
	}
	b.reading = []byte{0, 60, 0x40}
	b.factors = []byte{0, 0, 3, 0, 0, 0, 0, 0}
	second, err := c.GetSensorReadingConverted(context.Background(), meta)
	if err != nil {
		t.Fatal(err)
	}
	if !first.IsReadingValid() || first.Value != 96 || first.ReadingFactors.M != 2 {
		t.Errorf("first sample changed: %+v", first)
	}
	if second.Value != 180 || second.ReadingFactors.M != 3 || !second.EventMessagesDisabled || meta.SDRReadingFactors.M != 1 {
		t.Fatalf("samples: %+v %+v, multiplier %d", first, second, meta.SDRReadingFactors.M)
	}
	if b.sdrRequests != 0 {
		t.Errorf("GetSensorReadingConverted looked up %d SDRs", b.sdrRequests)
	}
	if len(b.requests) != 4 {
		t.Fatalf("expected two samples and two factor requests, got %v", b.requests)
	}
	for _, r := range b.requests {
		if r.TargetAddr != 0x2c || r.LUN != 2 {
			t.Errorf("target: %+v", r)
		}
	}
}

func TestGetSensorFromSDRResamplesWithoutChangingRecord(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sensorBackend{reading: []byte{0, 12, 0xc0, 0x80, 1}}
	c.openipmi.backend = b
	sdr := &types.SDR{RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeCompactSensor}, Compact: &types.SDRCompact{SensorNumber: 1, SensorEventReadingType: types.EventReadingTypeSensorSpecific}}
	ctx := context.Background()
	for _, stored := range []float64{0, 52} {
		sdr.Compact.SensorValue = stored
		if stored != 0 {
			sdr.Compact.SensorStatus = "N/A"
			sdr.Compact.ReadingError = context.DeadlineExceeded
		}
		b.requests = nil
		s, err := c.GetSensorFromSDR(ctx, sdr)
		if err != nil {
			t.Fatal(err)
		}
		if b.sdrRequests != 0 {
			t.Errorf("GetSensorFromSDR looked up %d SDRs", b.sdrRequests)
		}
		if s.Raw != 12 || s.Status() != "0x8001" || s.ReadingError != nil || !isErrOfCompletionCodes(s.DetailError, 0xc1) || len(b.requests) != 2 {
			t.Fatalf("sensor %v, requests %v", s, b.requests)
		}
		if sdr.Compact.SensorValue != stored || (stored != 0 && !errors.Is(sdr.Compact.ReadingError, context.DeadlineExceeded)) {
			t.Error("input SDR changed")
		}
	}
	b.reading = []byte{0xc1}
	if _, err := c.GetSensorFromSDR(ctx, sdr); !isErrOfCompletionCodes(err, 0xc1) {
		t.Errorf("reading error: %v", err)
	}
}

func TestGetSensorReadingConvertedCancelledBeforeRequest(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sensorBackend{}
	c.openipmi.backend = b
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	meta, err := nonlinearSDR().SensorMeta()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSensorReadingConverted(ctx, meta); !errors.Is(err, context.Canceled) || len(b.requests) != 0 {
		t.Errorf("requests %v, error %v", b.requests, err)
	}
}

func TestSensorThresholdAndHysteresis(t *testing.T) {
	s, err := sampleSensor(t, &sensorBackend{reading: []byte{0, 10, 0xc0}, thresholds: []byte{0, 8, 0, 0, 0, 0, 0, 0}, hysteresis: []byte{0, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	if s.DetailError != nil || s.Hysteresis == nil || s.Hysteresis.Positive != 2 || s.Hysteresis.NegativeRaw != 3 || s.Events != nil || s.ThresholdStr(types.SensorThresholdType_UNC) != "0.000" {
		t.Fatalf("sensor %v details %v", s, s.DetailError)
	}
}

func TestSensorEmptyEventResponse(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sensorBackend{reading: []byte{0, 0, 0xc0, 1}, events: []byte{0, 0xc0, 0}}
	c.openipmi.backend = b
	sdr := &types.SDR{RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeCompactSensor}, Compact: &types.SDRCompact{SensorEventReadingType: types.EventReadingTypeSensorSpecific}}
	s, err := c.GetSensorFromSDR(context.Background(), sdr)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsDiscrete() || !s.ActiveStates.State_0 || s.Events == nil || len(s.Events.Occurred) != 0 || s.DetailError != nil || s.Thresholds != nil {
		t.Fatalf("discrete events %+v, error %v", s.Events, s.DetailError)
	}
}
