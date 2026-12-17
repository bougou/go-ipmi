package client

import (
	"context"
	"fmt"
	"iter"

	"github.com/bougou/go-ipmi/pkg/types"
)

type SensorFilterOption func(sensor *types.Sensor) bool

func SensorFilterOptionIsThreshold(sensor *types.Sensor) bool {
	return sensor.IsThreshold()
}

func SensorFilterOptionIsReadingValid(sensor *types.Sensor) bool {
	return sensor.IsReadingValid()
}

// Sensor is matched if the sensor type of the sensor is one of the given sensor types.
func SensorFilterOptionIsSensorType(sensorTypes ...types.SensorType) func(sensor *types.Sensor) bool {
	return func(sensor *types.Sensor) bool {
		for _, sensorType := range sensorTypes {
			if sensor.SensorType == sensorType {
				return true
			}
		}
		return false
	}
}

// GetSensors retrieves all sensors with their current readings and status.
// Check Sensor.ReadingError and Sensor.DetailError for per-sensor failures.
// A failed SDR walk, invalid response, or insufficient privilege stops the list.
//
// Filter behavior:
//   - If no filter options are provided, returns all sensors
//   - If filter options are provided, returns only sensors that pass ALL filters (logical AND)
//   - For logical OR filtering, use GetSensorsAny instead
//
// Example usage:
//
//	// Get all fan sensors
//	sensors, err := c.GetSensors(ctx, client.SensorFilterOptionIsSensorType(types.SensorTypeFan))
//
//	// Get all temperature sensors with valid readings
//	sensors, err := c.GetSensors(ctx,
//	    client.SensorFilterOptionIsSensorType(types.SensorTypeTemperature),
//	    client.SensorFilterOptionIsReadingValid)
func (c *Client) GetSensors(ctx context.Context, filterOptions ...SensorFilterOption) ([]*types.Sensor, error) {
	sensors := make([]*types.Sensor, 0)
	err := c.walkSensors(ctx, filterOptions, func(sensor *types.Sensor) bool {
		sensors = append(sensors, sensor)
		return true
	})
	if err != nil {
		return nil, err
	}
	return sensors, nil
}

// GetSensorsAny retrieves all sensors with their current readings and status.
//
// Filter behavior:
//   - If no filter options are provided, returns no sensors
//   - If filter options are provided, returns sensors that pass ANY of the filters (logical OR)
//   - For logical AND filtering, use GetSensors instead
//
// Example usage:
//
//	// Get sensors that are either temperature or voltage sensors
//	sensors, err := c.GetSensorsAny(ctx,
//	    client.SensorFilterOptionIsSensorType(types.SensorTypeTemperature),
//	    client.SensorFilterOptionIsSensorType(types.SensorTypeVoltage))
func (c *Client) GetSensorsAny(ctx context.Context, filterOptions ...SensorFilterOption) ([]*types.Sensor, error) {
	return c.GetSensors(ctx, matchesAnySensorFilter(filterOptions))
}

func matchesAnySensorFilter(filters []SensorFilterOption) SensorFilterOption {
	return func(sensor *types.Sensor) bool {
		for _, filter := range filters {
			if filter(sensor) {
				return true
			}
		}
		return false
	}
}

// GetSensorsStream behaves like GetSensors, but returns an iterator of sensors instead of a slice.
func (c *Client) GetSensorsStream(ctx context.Context, filterOptions ...SensorFilterOption) iter.Seq[*types.Result[types.Sensor]] {
	return func(yield func(*types.Result[types.Sensor]) bool) {
		err := c.walkSensors(ctx, filterOptions, func(sensor *types.Sensor) bool {
			return yield(&types.Result[types.Sensor]{Ok: sensor})
		})
		if err != nil && ctx.Err() == nil {
			yield(&types.Result[types.Sensor]{Err: err})
		}
	}
}

// GetSensorMetadata returns the metadata for each Full or Compact sensor in
// repository order. It reads no live values, so you can select the sensors
// you want before calling GetSensorReadingConverted.
func (c *Client) GetSensorMetadata(ctx context.Context) ([]types.SensorMeta, error) {
	metadata := make([]types.SensorMeta, 0)
	for meta, err := range c.walkSensorMetadata(ctx) {
		if err != nil {
			return nil, err
		}
		metadata = append(metadata, meta)
	}
	return metadata, nil
}

func (c *Client) walkSensorMetadata(ctx context.Context) iter.Seq2[types.SensorMeta, error] {
	return func(yield func(types.SensorMeta, error) bool) {
		for sdr, err := range c.walkSDRs(ctx) {
			if err != nil {
				yield(types.SensorMeta{}, err)
				return
			}
			switch sdr.RecordHeader.RecordType {
			case types.SDRRecordTypeFullSensor, types.SDRRecordTypeCompactSensor:
				meta, err := sdr.SensorMeta()
				if !yield(meta, err) || err != nil {
					return
				}
			}
		}
	}
}

// walkSensors reads SDR metadata first so each matching record needs only one live sample.
func (c *Client) walkSensors(ctx context.Context, filters []SensorFilterOption, yield func(*types.Sensor) bool) error {
records:
	for meta, err := range c.walkSensorMetadata(ctx) {
		if err != nil {
			return err
		}
		sensor, err := c.readSensor(ctx, meta)
		if err != nil {
			return fmt.Errorf("read sensor for SDR %#04x: %w", meta.RecordID, err)
		}
		for _, filter := range filters {
			if !filter(sensor) {
				continue records
			}
		}
		if !yield(sensor) {
			return nil
		}
	}
	return nil
}

// GetSensorsAnyStream behaves like GetSensorsAny, but returns an iterator of sensors instead of a slice.
func (c *Client) GetSensorsAnyStream(ctx context.Context, filterOptions ...SensorFilterOption) iter.Seq[*types.Result[types.Sensor]] {
	return c.GetSensorsStream(ctx, matchesAnySensorFilter(filterOptions))
}

// GetSensorByID returns the first sensor with this number. As with GetSensors,
// check Sensor.ReadingError and Sensor.DetailError for recoverable failures.
func (c *Client) GetSensorByID(ctx context.Context, sensorNumber uint8) (*types.Sensor, error) {
	sdr, err := c.getSDRBySensorIDRaw(ctx, sensorNumber)
	if err != nil {
		return nil, err
	}

	return c.readSensorRecord(ctx, sdr)
}

// GetSensorByName looks up a sensor by name with the same error handling as GetSensorByID.
func (c *Client) GetSensorByName(ctx context.Context, sensorName string) (*types.Sensor, error) {
	sdr, err := c.getSDRBySensorNameRaw(ctx, sensorName)
	if err != nil {
		return nil, err
	}

	return c.readSensorRecord(ctx, sdr)
}

// GetSensorFromSDR takes a fresh sample and requests details without looking up
// the record again. It ignores previous readings and leaves the SDR unchanged.
// Reading failures are returned directly. Optional detail failures are in Sensor.DetailError.
func (c *Client) GetSensorFromSDR(ctx context.Context, sdr *types.SDR) (*types.Sensor, error) {
	sensor, err := c.readSensorRecord(ctx, sdr)
	if err != nil {
		return nil, err
	}
	if sensor.ReadingError != nil {
		return nil, sensor.ReadingError
	}
	return sensor, nil
}

func (c *Client) readSensorRecord(ctx context.Context, sdr *types.SDR) (*types.Sensor, error) {
	meta, err := sdr.SensorMeta()
	if err != nil {
		return nil, err
	}
	return c.readSensor(ctx, meta)
}

// Lookups and lists keep the SDR metadata even if one reading fails.
func (c *Client) readSensor(ctx context.Context, meta types.SensorMeta) (*types.Sensor, error) {
	reading, err := c.GetSensorReadingConverted(ctx, meta)
	if err != nil && !recoverableSensorError(ctx, err) {
		return nil, err
	}
	sensor := &types.Sensor{SensorMeta: meta, SensorReading: reading, ReadingError: err}
	if err := c.addSensorDetails(ctx, sensor); err != nil {
		return nil, err
	}
	return sensor, nil
}

// Detail errors preserve the sample for both lists and individual queries.
func (c *Client) addSensorDetails(ctx context.Context, sensor *types.Sensor) error {
	if sensor.ReadingError != nil || sensor.NotPresent || sensor.ScanningDisabled {
		return nil
	}
	// Without a raw sample there are no dynamic factors for threshold conversion.
	if !sensor.ReadingAvailable && sensor.LinearizationFunc.IsNonLinear() {
		return nil
	}
	if err := c.readSensorDetails(ctx, sensor); err != nil {
		if !recoverableSensorError(ctx, err) {
			return err
		}
		c.Debugf("%s\n", err)
		sensor.DetailError = err
	}
	return nil
}

// Allow a single request timeout or sensor completion code. Transport and
// session failures must propagate. CodeOK with an error means decoding failed.
func recoverableSensorError(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if resp, ok := types.IsResponseError(err); ok {
		return resp.CompletionCode() != types.CodeOK && resp.CompletionCode() != types.CodeInsufficientPrivilege
	}
	return IsRequestTimeout(err)
}
