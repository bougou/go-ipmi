package types

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestSensorMetaRejectsMissingOrUnsupportedRecord(t *testing.T) {
	for _, sdr := range []*SDR{
		nil, {},
		{RecordHeader: &SDRHeader{RecordType: SDRRecordTypeEventOnly}},
		{RecordHeader: &SDRHeader{RecordType: SDRRecordTypeFullSensor}},
		{RecordHeader: &SDRHeader{RecordType: SDRRecordTypeCompactSensor}},
	} {
		if _, err := sdr.SensorMeta(); err == nil {
			t.Error("expected a metadata error")
		}
	}
}

func TestSensorMetaUsesOnlyMetadata(t *testing.T) {
	full := &SDRFull{GeneratorID: 0x022c, SensorNumber: 7, IDStringBytes: []byte(" Temp "), SensorEventReadingType: EventReadingTypeThreshold, ReadingFactors: ReadingFactors{M: 3}, SensorValue: 77}
	full.Mask.Threshold.UNC.Readable = true
	sdr := &SDR{RecordHeader: &SDRHeader{RecordID: 42, RecordType: SDRRecordTypeFullSensor}, Full: full}
	meta, err := sdr.SensorMeta()
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "Temp" || meta.RecordID != 42 || meta.Key() != (SensorKey{GeneratorID: 0x022c, Number: 7}) || !meta.IsThresholdReadable(SensorThresholdType_UNC) || !meta.HasAnalogReading || meta.SDRReadingFactors.M != 3 {
		t.Fatalf("meta: %+v", meta)
	}
	full.IDStringBytes[1] = 'A'
	full.ReadingFactors.M = 9
	if meta.Name != "Temp" || meta.SDRReadingFactors.M != 3 {
		t.Error("metadata changed with original SDR")
	}
}

func TestSensorEmbeddedFieldsAndThresholds(t *testing.T) {
	s := Sensor{
		SensorMeta:    SensorMeta{Name: "CPU", EventReadingType: EventReadingTypeThreshold},
		SensorReading: SensorReading{ReadingAvailable: true},
	}
	if s.Name != "CPU" || !s.IsThresholdAndReadingValid() || s.Value != 0 {
		t.Fatal("promoted sensor fields or methods lost")
	}
	s.Raw = 42
	if s.SensorReading.Raw != 42 {
		t.Fatal("duplicate raw field")
	}
	if _, ok := s.Thresholds.Get(SensorThresholdType_UNC); ok {
		t.Error("nil thresholds returned a value")
	}
	s.ThresholdMask.UNC.Readable = true
	s.Thresholds = &SensorThresholds{UNC: SensorThresholdValue{Available: true, Raw: 12, Value: 0}}
	if v, ok := s.Thresholds.Get(SensorThresholdType_UNC); !ok || v.Raw != 12 || v.Value != 0 {
		t.Fatalf("threshold %+v, available %v", v, ok)
	}
	if v := s.SensorThreshold(SensorThresholdType_UNC); !v.Mask.Readable || v.Raw != 12 {
		t.Fatalf("legacy threshold %+v", v)
	}
	if _, ok := s.Thresholds.Get(SensorThresholdType_LNR); ok {
		t.Error("unavailable threshold reported as readable")
	}
}

func TestSensorJSONPromotesDistinctFactors(t *testing.T) {
	s := Sensor{
		SensorMeta:    SensorMeta{Name: "CPU", SDRReadingFactors: ReadingFactors{M: 1}},
		SensorReading: SensorReading{Value: 96, ReadingFactors: ReadingFactors{M: 2}},
		DetailError:   errors.New("unsupported"),
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Name                              string
		Value                             float64
		SDRReadingFactors, ReadingFactors ReadingFactors
		DetailError, ReadingError         json.RawMessage
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields.Name != "CPU" || fields.Value != 96 || fields.SDRReadingFactors.M != 1 || fields.ReadingFactors.M != 2 || fields.DetailError != nil || fields.ReadingError != nil {
		t.Fatalf("unexpected JSON fields %+v", fields)
	}
}
