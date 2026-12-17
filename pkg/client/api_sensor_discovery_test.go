package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/bougou/go-ipmi/pkg/open"
	"github.com/bougou/go-ipmi/pkg/types"
)

type sensorBackend struct {
	captureBackend
	reading     []byte
	err         error
	thresholds  []byte
	hysteresis  []byte
	events      []byte
	factors     []byte
	requests    []open.Request
	record      []byte
	sdrRequests int
}

func (b *sensorBackend) Send(_ context.Context, req *open.Request, _ time.Duration) ([]byte, error) {
	if req.NetFn == uint8(types.NetFnStorageRequest) && req.Cmd == types.CommandGetSDR.ID {
		b.sdrRequests++
		return append([]byte{0, 0xff, 0xff}, b.record...), nil
	}
	b.requests = append(b.requests, *req)
	switch req.Cmd {
	case types.CommandGetSensorReadingFactors.ID:
		return b.factors, nil
	case types.CommandGetSensorReading.ID:
		return b.reading, b.err
	case types.CommandGetSensorThresholds.ID:
		return b.thresholds, nil
	case types.CommandGetSensorHysteresis.ID:
		if b.hysteresis != nil {
			return b.hysteresis, nil
		}
	case types.CommandGetSensorEventStatus.ID:
		if b.events != nil {
			return b.events, nil
		}
	}
	return []byte{byte(types.CodeInvalidCommand)}, nil
}

func sampleSensor(t *testing.T, b *sensorBackend) (*types.Sensor, error) {
	t.Helper()
	c, _ := newOpenTestClient(t)
	c.openipmi.backend = b
	full := &types.SDRFull{SensorEventReadingType: types.EventReadingTypeThreshold, ReadingFactors: types.ReadingFactors{M: 1}}
	full.Mask.Threshold.UNC.Readable = true
	b.record = full.Pack(1)
	sensors, err := c.GetSensors(context.Background())
	if err != nil {
		return nil, err
	}
	if len(sensors) != 1 {
		t.Fatalf("got %d sensors, want one", len(sensors))
	}
	return sensors[0], nil
}

func TestSensorFatalErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend sensorBackend
	}{
		{"permission", sensorBackend{reading: []byte{byte(types.CodeInsufficientPrivilege)}}},
		{"permission on details", sensorBackend{reading: []byte{0, 48, 0xc0}, thresholds: []byte{byte(types.CodeInsufficientPrivilege)}}},
		{"malformed reading", sensorBackend{reading: []byte{0, 48}}},
		{"malformed thresholds", sensorBackend{reading: []byte{0, 48, 0xc0}, thresholds: []byte{0}}},
		{"connection closed", sensorBackend{err: net.ErrClosed}},
		{"session lost", sensorBackend{err: types.NewRmcpStatusError(types.RmcpStatusCodeInactiveSessionID)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := sampleSensor(t, &tc.backend)
			if err == nil {
				t.Fatal("expected a fatal error")
			}
			if tc.backend.err != nil && !errors.Is(err, tc.backend.err) {
				t.Fatalf("lost cause: %v", err)
			}
		})
	}
}

func TestSensorRequestDeadline(t *testing.T) {
	// WMI and OpenIPMI may time out while the caller's context is still active.
	timeout := fmt.Errorf("backend request: %w", context.DeadlineExceeded)
	s, err := sampleSensor(t, &sensorBackend{err: timeout})
	if err != nil {
		t.Fatal(err)
	}
	if !IsRequestTimeout(s.ReadingError) || !errors.Is(s.ReadingError, timeout) || s.IsReadingValid() {
		t.Fatalf("status %s, reading error %v", s.Status(), s.ReadingError)
	}

	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	if recoverableSensorError(ctx, timeout) {
		t.Fatal("caller deadline treated as a recoverable sensor timeout")
	}
}

func TestSingleSensorReadsOnce(t *testing.T) {
	c, reads := newSDRTestServer(t)
	s, err := c.GetSensorByName(context.Background(), "S1")
	if err != nil || s == nil || s.Value != 48 || reads[1].Load() != 1 {
		t.Fatalf("reading %v, requests %d, error %v", s, reads[1].Load(), err)
	}
	s, err = c.GetSensorByID(context.Background(), sdrTestCCError)
	if err != nil || s == nil || s.Name != "S2" || s.IsReadingValid() || !isErrOfCompletionCodes(s.ReadingError, 0xff) {
		t.Fatalf("lookup by ID: sensor %+v, error %v", s, err)
	}
	s, err = c.GetSensorByName(context.Background(), "S3")
	if err != nil || s == nil || s.Number != sdrTestSilent || s.IsReadingValid() || !IsRequestTimeout(s.ReadingError) {
		t.Fatalf("lookup by name: sensor %+v, error %v", s, err)
	}
	for _, n := range []uint8{sdrTestCCError, sdrTestSilent} {
		if got := reads[n].Load(); got != 1 {
			t.Errorf("sensor %d: got %d readings, want 1", n, got)
		}
	}
}

func TestSensorLookupPropagatesInsufficientPrivilege(t *testing.T) {
	c, _ := newOpenTestClient(t)
	c.openipmi.backend = &sensorBackend{
		record:  (&types.SDRFull{SensorNumber: 7}).Pack(1),
		reading: []byte{byte(types.CodeInsufficientPrivilege)},
	}
	s, err := c.GetSensorByID(context.Background(), 7)
	if s != nil || !isErrOfCompletionCodes(err, byte(types.CodeInsufficientPrivilege)) {
		t.Fatalf("sensor %v, error %v", s, err)
	}
}

func TestEnhanceSDRReadsOnlyCurrentValue(t *testing.T) {
	c, _ := newOpenTestClient(t)
	// A detail request would fail with insufficient privilege.
	c.openipmi.backend = &sensorBackend{
		reading:    []byte{0, 48, 0xc0},
		thresholds: []byte{byte(types.CodeInsufficientPrivilege)},
	}
	sdr := &types.SDR{
		RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeFullSensor},
		Full: &types.SDRFull{
			SensorEventReadingType: types.EventReadingTypeThreshold,
			ReadingFactors:         types.ReadingFactors{M: 1},
		},
	}
	if err := c.enhanceSDR(context.Background(), sdr); err != nil {
		t.Fatal(err)
	}
	if sdr.Full.SensorValue != 48 || sdr.Full.SensorStatus != "ok" || sdr.Full.ReadingError != nil {
		t.Fatalf("reading = %v, status = %s", sdr.Full.SensorValue, sdr.Full.SensorStatus)
	}
	if _, err := c.GetSensorFromSDR(context.Background(), sdr); !isErrOfCompletionCodes(err, uint8(types.CodeInsufficientPrivilege)) {
		t.Fatalf("sensor query should report the threshold request failure, got %v", err)
	}
}

func TestEnhanceFullSDRPreservesReadingError(t *testing.T) {
	c, _ := newOpenTestClient(t)
	c.openipmi.backend = &sensorBackend{reading: []byte{0xff}}
	sdr := &types.SDR{
		RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeFullSensor},
		Full:         &types.SDRFull{},
	}
	if err := c.enhanceSDR(context.Background(), sdr); err != nil {
		t.Fatal(err)
	}
	if sdr.Full.SensorStatus != "N/A" || !isErrOfCompletionCodes(sdr.Full.ReadingError, 0xff) {
		t.Fatalf("status = %s, error = %v", sdr.Full.SensorStatus, sdr.Full.ReadingError)
	}
}

func TestSensorReadingFailures(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		reply                []byte
		notPresent, disabled bool
		code                 types.CompletionCode
	}{
		{"absent", []byte{0xcb}, true, false, 0},
		{"scanning disabled", []byte{0, 48, 0x80}, false, true, 0},
		{"unavailable", []byte{0, 48, 0xe0}, false, false, 0},
		{"unsupported", []byte{0xc1}, false, false, types.CodeInvalidCommand},
		{"BMC error", []byte{0xff}, false, false, types.CodeUnspecifiedError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := sampleSensor(t, &sensorBackend{reading: tc.reply, thresholds: []byte{0xc1}})
			if err != nil {
				t.Fatal(err)
			}
			if s.IsReadingValid() || s.NotPresent != tc.notPresent || s.ScanningDisabled != tc.disabled {
				t.Fatalf("unexpected sensor state: %v", s)
			}
			if tc.code == types.CodeOK {
				if s.ReadingError != nil {
					t.Fatalf("unexpected reading error: %v", s.ReadingError)
				}
			} else if !isErrOfCompletionCodes(s.ReadingError, uint8(tc.code)) {
				t.Fatalf("reading error %v, want code %#02x", s.ReadingError, tc.code)
			}
			if !s.IsThresholdReadable(types.SensorThresholdType_UNC) {
				t.Error("lost SDR readability after a reading failure")
			}
			if s.Thresholds != nil {
				t.Error("unexpected successful threshold query")
			}
			if got := s.ThresholdStr(types.SensorThresholdType_UNC); got != "N/A" {
				t.Fatalf("missing threshold = %s", got)
			}
		})
	}
}

func TestSensorDetailsKeepReading(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reply     []byte
		available bool
		want      string
		code      types.CompletionCode
	}{
		{"threshold error", []byte{0xff}, false, "N/A", types.CodeUnspecifiedError},
		{"empty readable mask", []byte{0, 0, 0, 0, 0, 80, 0, 0}, true, "N/A", types.CodeInvalidCommand},
		{"hysteresis unsupported", []byte{0, 8, 0, 0, 0, 80, 0, 0}, true, "80.000", types.CodeInvalidCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := sampleSensor(t, &sensorBackend{reading: []byte{0, 48, 0xc0}, thresholds: tc.reply})
			if err != nil {
				t.Fatal(err)
			}
			if s.ReadingStr() != "48.000" || s.ReadingError != nil || !isErrOfCompletionCodes(s.DetailError, uint8(tc.code)) {
				t.Fatalf("reading %s, error %v, detail %v", s.ReadingStr(), s.ReadingError, s.DetailError)
			}
			if (s.Thresholds != nil) != tc.available || !s.IsThresholdReadable(types.SensorThresholdType_UNC) {
				t.Fatalf("threshold response available = %t, SDR mask = %+v", (s.Thresholds != nil), s.ThresholdMask)
			}
			if got := s.ThresholdStr(types.SensorThresholdType_UNC); got != tc.want {
				t.Fatalf("upper threshold = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSensorThresholdsPreserveSDRMask(t *testing.T) {
	// The SDR advertises only UNC. Have the BMC mark one value at a time.
	thresholds := []types.SensorThresholdType{
		types.SensorThresholdType_LNC, types.SensorThresholdType_LCR, types.SensorThresholdType_LNR,
		types.SensorThresholdType_UNC, types.SensorThresholdType_UCR, types.SensorThresholdType_UNR,
	}
	for bit, returned := range thresholds {
		t.Run(returned.Abbr(), func(t *testing.T) {
			s, err := sampleSensor(t, &sensorBackend{
				reading:    []byte{0, 48, 0xc0},
				thresholds: []byte{0, 1 << bit, 10, 5, 1, 80, 0, 95},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, threshold := range thresholds {
				if s.IsThresholdReadable(threshold) != (threshold == types.SensorThresholdType_UNC) {
					t.Errorf("response changed SDR readability for %s", threshold)
				}
				if s.IsThresholdValueAvailable(threshold) != (threshold == returned) {
					t.Errorf("incorrect availability for %s", threshold)
				}
			}
			want := []string{"10.000", "5.000", "1.000", "80.000", "0.000", "95.000"}
			if got := s.ThresholdStr(returned); got != want[bit] {
				t.Errorf("%s = %s, want %s", returned, got, want[bit])
			}
		})
	}
}

func TestDiscreteSensorKeepsReadingOnEventError(t *testing.T) {
	c, _ := newOpenTestClient(t)
	c.openipmi.backend = &sensorBackend{reading: []byte{0, 0, 0xc0, 0x80, 0x01}}
	sdr := &types.SDR{
		RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeCompactSensor},
		Compact:      &types.SDRCompact{SensorEventReadingType: types.EventReadingTypeSensorSpecific},
	}
	s, err := c.GetSensorFromSDR(context.Background(), sdr)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status() != "0x8001" || !isErrOfCompletionCodes(s.DetailError, uint8(types.CodeInvalidCommand)) {
		t.Fatalf("status %s, event error %v", s.Status(), s.DetailError)
	}
}

func nonlinearSDR() *types.SDR {
	return &types.SDR{
		RecordHeader: &types.SDRHeader{RecordType: types.SDRRecordTypeFullSensor},
		Full: &types.SDRFull{
			SensorNumber:           7,
			SensorEventReadingType: types.EventReadingTypeThreshold,
			ReadingFactors:         types.ReadingFactors{M: 1},
			LinearizationFunc:      types.LinearizationFunc_NonLinear,
		},
	}
}

func TestNonlinearSample(t *testing.T) {
	c, _ := newOpenTestClient(t)
	b := &sensorBackend{
		reading:    []byte{0, 48, 0xc0},
		factors:    []byte{0, 0, 2, 0, 0, 0, 0, 0}, // M = 2 for raw 48
		thresholds: []byte{0xc1},
	}
	c.openipmi.backend = b
	sdr := nonlinearSDR()
	if err := c.enhanceSDR(context.Background(), sdr); err != nil {
		t.Fatal(err)
	}
	if sdr.Full.SensorValue != 96 || sdr.Full.ReadingFactors.M != 1 {
		t.Errorf("enhanced value %v, SDR multiplier %d", sdr.Full.SensorValue, sdr.Full.ReadingFactors.M)
	}
	if len(b.requests) != 2 || b.requests[1].Cmd != types.CommandGetSensorReadingFactors.ID || !slices.Equal(b.requests[1].Data, []byte{7, 48}) {
		t.Errorf("expected one reading and factors for that reading, got %+v", b.requests)
	}
	s, err := c.GetSensorFromSDR(context.Background(), sdr)
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsReadingValid() || s.Value != 96 || s.Value != s.ConvertReading(s.Raw) {
		t.Errorf("inconsistent sample: raw %d, value %v, multiplier %d", s.Raw, s.Value, s.ReadingFactors.M)
	}
}

func TestNonlinearFactorFailure(t *testing.T) {
	c, _ := newOpenTestClient(t)
	sdr := nonlinearSDR()
	c.openipmi.backend = &sensorBackend{record: sdr.Full.Pack(1), reading: []byte{0, 48, 0xc0}, factors: []byte{0xc1}}
	if err := c.enhanceSDR(context.Background(), sdr); err != nil {
		t.Fatal(err)
	}
	if sdr.Full.SensorStatus != "N/A" || !isErrOfCompletionCodes(sdr.Full.ReadingError, 0xc1) {
		t.Errorf("status %s, error %v", sdr.Full.SensorStatus, sdr.Full.ReadingError)
	}
	if _, err := c.GetSensorFromSDR(context.Background(), sdr); !isErrOfCompletionCodes(err, 0xc1) {
		t.Errorf("factor error = %v", err)
	}
	s, err := c.GetSensorByID(context.Background(), 7)
	if err != nil || s == nil || s.Raw != 48 || s.IsReadingValid() || !isErrOfCompletionCodes(s.ReadingError, 0xc1) || s.DetailError != nil {
		t.Fatalf("lookup after conversion failure: sensor %+v, error %v", s, err)
	}
}

func TestSensorRequestTargetAndOrder(t *testing.T) {
	c, _ := newOpenTestClient(t)
	full := nonlinearSDR().Full
	full.GeneratorID = 0x022c
	b := &sensorBackend{
		record:     full.Pack(1),
		reading:    []byte{0, 48, 0xc0},
		factors:    []byte{0, 0, 2, 0, 0, 0, 0, 0},
		thresholds: []byte{0, 8, 0, 0, 0, 80, 0, 0},
	}
	c.openipmi.backend = b
	s, err := c.GetSensorByID(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if s.Value != 96 || s.Thresholds == nil || !isErrOfCompletionCodes(s.DetailError, 0xc1) {
		t.Fatalf("value %v, thresholds %v, details %v", s.Value, (s.Thresholds != nil), s.DetailError)
	}
	want := []uint8{types.CommandGetSensorReading.ID, types.CommandGetSensorReadingFactors.ID, types.CommandGetSensorThresholds.ID, types.CommandGetSensorHysteresis.ID}
	var got []uint8
	for _, req := range b.requests {
		got = append(got, req.Cmd)
		if req.TargetAddr != 0x2c || req.LUN != 2 || len(req.Data) == 0 || req.Data[0] != 7 {
			t.Errorf("wrong sensor target: %+v", req)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands %v, want %v", got, want)
	}
}

func TestNonlinearListRejectsUnconvertedSample(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       byte
		wantRequests int
	}{
		{"factor error", 0xc0, 2},
		{"reading unavailable", 0xe0, 1},
		{"scanning disabled", 0x80, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newOpenTestClient(t)
			b := &sensorBackend{record: nonlinearSDR().Full.Pack(1), reading: []byte{0, 48, tc.status}, factors: []byte{0xc1}}
			c.openipmi.backend = b
			list, err := c.GetSensors(context.Background())
			if err != nil || len(list) != 1 {
				t.Fatalf("list %v, err %v", list, err)
			}
			s := list[0]
			if s.IsReadingValid() || s.Raw != 48 || s.DetailError != nil || len(b.requests) != tc.wantRequests {
				t.Fatalf("reading %s, raw %d, detail error %v, requests %+v", s.ReadingStr(), s.Raw, s.DetailError, b.requests)
			}
			if tc.status == 0xc0 && !isErrOfCompletionCodes(s.ReadingError, 0xc1) {
				t.Errorf("missing factor error %v", s.ReadingError)
			}
			if tc.status != 0xc0 && s.ReadingError != nil {
				t.Errorf("unexpected error %v", s.ReadingError)
			}
		})
	}
}
