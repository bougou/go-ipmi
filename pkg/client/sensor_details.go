package client

import (
	"context"
	"fmt"

	"github.com/bougou/go-ipmi/pkg/types"
)

func (c *Client) readSensorDetails(ctx context.Context, sensor *types.Sensor) error {
	ctx = sensorCommandContext(ctx, sensor.GeneratorID)
	if sensor.IsThreshold() && sensor.SensorUnit.IsAnalog() {
		return c.fillSensorThreshold(ctx, sensor)
	}
	return c.fillSensorDiscrete(ctx, sensor)
}

// fillSensorDiscrete retrieves and fills extra sensor attributes for given discrete sensor.
func (c *Client) fillSensorDiscrete(ctx context.Context, sensor *types.Sensor) error {
	statusRes, err := c.GetSensorEventStatus(ctx, sensor.Number)
	if err != nil {
		return fmt.Errorf("GetSensorEventStatus for sensor %#02x failed, err: %w", sensor.Number, err)
	}
	sensor.Events = &types.SensorEventStatus{Occurred: statusRes.SensorEventFlag.TrueEvents()}
	return nil
}

// fillSensorThreshold retrieves and fills sensor attributes for given threshold sensor.
func (c *Client) fillSensorThreshold(ctx context.Context, sensor *types.Sensor) error {
	if sensor.SDRRecordType != types.SDRRecordTypeFullSensor {
		return nil
	}

	thresholdRes, err := c.GetSensorThresholds(ctx, sensor.Number)
	if err != nil {
		return fmt.Errorf("GetSensorThresholds for sensor %#02x failed, err: %w", sensor.Number, err)
	}
	value := func(raw uint8, available bool) types.SensorThresholdValue {
		return types.SensorThresholdValue{Raw: raw, Available: available, Value: sensor.ConvertReading(raw)}
	}
	sensor.Thresholds = &types.SensorThresholds{
		LNC: value(thresholdRes.LNC_Raw, thresholdRes.LNC_Readable),
		LCR: value(thresholdRes.LCR_Raw, thresholdRes.LCR_Readable),
		LNR: value(thresholdRes.LNR_Raw, thresholdRes.LNR_Readable),
		UNC: value(thresholdRes.UNC_Raw, thresholdRes.UNC_Readable),
		UCR: value(thresholdRes.UCR_Raw, thresholdRes.UCR_Readable),
		UNR: value(thresholdRes.UNR_Raw, thresholdRes.UNR_Readable),
	}

	hysteresisRes, err := c.GetSensorHysteresis(ctx, sensor.Number)
	if err != nil {
		return fmt.Errorf("GetSensorHysteresis for sensor %#02x failed, err: %w", sensor.Number, err)
	}
	sensor.Hysteresis = &types.SensorHysteresis{
		PositiveRaw: hysteresisRes.PositiveRaw,
		NegativeRaw: hysteresisRes.NegativeRaw,
		Positive:    sensor.ConvertSensorHysteresis(hysteresisRes.PositiveRaw),
		Negative:    sensor.ConvertSensorHysteresis(hysteresisRes.NegativeRaw),
	}
	return nil
}
