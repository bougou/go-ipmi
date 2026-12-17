package types

import "fmt"

// SensorReading is one sample. ReadingFactors contains the factors used for
// this sample, which may differ from the SDR's static factors.
type SensorReading struct {
	Raw   uint8
	Value float64

	ReadingAvailable      bool
	NotPresent            bool
	ScanningDisabled      bool
	EventMessagesDisabled bool

	ReadingFactors  ReadingFactors
	ThresholdStatus SensorThresholdStatus
	ActiveStates    Mask_DiscreteEvent
	OptionalData1   uint8
	OptionalData2   uint8
}

// IsReadingValid reports whether the caller may use the reading, including zero.
func (r SensorReading) IsReadingValid() bool {
	return r.ReadingAvailable && !r.NotPresent && !r.ScanningDisabled
}

// StatusFor formats threshold alarms or discrete state bytes for a sensor.
func (r SensorReading) StatusFor(meta SensorMeta) string {
	if !r.IsReadingValid() {
		return SensorStatusNoSensor
	}
	if meta.IsThreshold() {
		return string(r.ThresholdStatus)
	}
	return fmt.Sprintf("0x%02x%02x", r.OptionalData1, r.OptionalData2)
}
