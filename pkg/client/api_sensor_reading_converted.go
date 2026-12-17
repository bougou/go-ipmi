package client

import (
	"context"
	"fmt"

	"github.com/bougou/go-ipmi/pkg/types"
)

func sensorCommandContext(ctx context.Context, generator types.GeneratorID) context.Context {
	target := (&CommandContext{}).
		WithResponderAddr(generator.OwnerID()).
		WithResponderLUN(generator.LUN())
	return WithCommandContext(ctx, target)
}

// GetSensorReadingConverted uses meta to address the sensor and convert its
// current reading. Nonlinear sensors may need a second request for conversion
// factors. Check IsReadingValid before using Value, even when err is nil.
//
// Reuse metadata from GetSensorMetadata or SDR.SensorMeta across polls.
// For thresholds and event status as well, use GetSensorFromSDR.
func (c *Client) GetSensorReadingConverted(ctx context.Context, meta types.SensorMeta) (types.SensorReading, error) {
	if err := ctx.Err(); err != nil {
		return types.SensorReading{}, err
	}
	if meta.SDRRecordType != types.SDRRecordTypeFullSensor && meta.SDRRecordType != types.SDRRecordTypeCompactSensor {
		return types.SensorReading{}, fmt.Errorf("no live sensor for %s record", meta.SDRRecordType)
	}
	ctx = sensorCommandContext(ctx, meta.GeneratorID)
	r := types.SensorReading{ReadingFactors: meta.SDRReadingFactors}
	res, err := c.GetSensorReading(ctx, meta.Number)
	if isErrOfCompletionCodes(err, uint8(types.CodeRequestedDataNotPresent)) {
		r.NotPresent = true
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("GetSensorReading for sensor %#02x failed: %w", meta.Number, err)
	}
	r.Raw = res.Reading
	r.ScanningDisabled = res.SensorScanningDisabled
	r.ReadingAvailable = !res.ReadingUnavailable
	r.EventMessagesDisabled = res.EventMessagesDisabled
	r.ThresholdStatus = res.ThresholdStatus()
	r.ActiveStates = res.ActiveStates
	r.OptionalData1 = res.OptionalData1
	r.OptionalData2 = res.OptionalData2
	if !r.IsReadingValid() {
		return r, nil
	}
	if !meta.HasAnalogReading {
		r.Value = float64(r.Raw)
		return r, nil
	}
	if meta.LinearizationFunc.IsNonLinear() {
		factors, err := c.GetSensorReadingFactors(ctx, meta.Number, r.Raw)
		if err != nil {
			r.ReadingAvailable = false
			return r, fmt.Errorf("GetSensorReadingFactors for sensor %#02x failed: %w", meta.Number, err)
		}
		r.ReadingFactors = factors.ReadingFactors
	}
	r.Value = types.ConvertReading(r.Raw, meta.SensorUnit.AnalogDataFormat, r.ReadingFactors, meta.LinearizationFunc)
	return r, nil
}
