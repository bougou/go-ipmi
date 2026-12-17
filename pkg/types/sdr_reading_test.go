package types

import (
	"strings"
	"testing"
)

func TestSDRReadingDisplay(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		value        float64
		want         string
	}{
		{"unavailable", SensorStatusNoSensor, 0, "N/A"},
		{"unavailable with raw value", SensorStatusNoSensor, 42, "N/A"},
		{"zero with alarm", SensorThresholdStatus_LNR, 0, "0.00"},
		{"valid", SensorThresholdStatus_OK, 48, "48.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sdr := range []*SDR{
				{RecordHeader: &SDRHeader{RecordType: SDRRecordTypeFullSensor}, Full: &SDRFull{SensorStatus: tc.status, SensorValue: tc.value}},
				{RecordHeader: &SDRHeader{RecordType: SDRRecordTypeCompactSensor}, Compact: &SDRCompact{SensorStatus: tc.status, SensorValue: tc.value}},
			} {
				if got := sdrToRow(sdr)["SensorValue"]; got != tc.want {
					t.Errorf("%s value = %q, want %q", sdr.RecordHeader.RecordType, got, tc.want)
				}
				if !strings.Contains(sdr.String(), "Sensor Reading         : "+tc.want) {
					t.Errorf("%s detail missing reading %s", sdr.RecordHeader.RecordType, tc.want)
				}
			}
		})
	}
}

func TestSensorUnavailableReading(t *testing.T) {
	s := Sensor{SensorReading: SensorReading{Raw: 42, Value: 42}}
	if !strings.Contains(s.String(), "Sensor Value         : N/A") {
		t.Error("unavailable sensor displayed a numeric value")
	}
	s.ScanningDisabled = true
	s.ReadingAvailable = true
	if s.IsReadingValid() {
		t.Error("a sensor with scanning disabled passed the valid reading filter")
	}
}
