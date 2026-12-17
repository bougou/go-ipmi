package client

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/bougou/go-ipmi/pkg/types"
)

// walkSDRs follows the repository links without sampling sensors. Only filtered
// raw queries request header peeks. Peeking would cost an extra round trip for
// every match in a full inventory.
func (c *Client) walkSDRs(ctx context.Context, peekTypes ...types.SDRRecordType) iter.Seq2[*types.SDR, error] {
	return func(yield func(*types.SDR, error) bool) {
		for id := uint16(0); id != 0xffff; {
			if err := ctx.Err(); err != nil {
				yield(nil, err)
				return
			}
			if len(peekTypes) > 0 {
				header, next, err := c.GetSDRHeader(ctx, id)
				if err != nil {
					yield(nil, fmt.Errorf("read SDR header %#04x: %w", id, err))
					return
				}
				if !slices.Contains(peekTypes, header.RecordType) {
					id = next
					continue
				}
				if err := ctx.Err(); err != nil {
					yield(nil, err)
					return
				}
			}
			sdr, err := c.GetSDRParsed(ctx, id)
			if err != nil {
				yield(nil, fmt.Errorf("read SDR %#04x: %w", id, err))
				return
			}
			id = sdr.NextRecordID
			// The repository may have changed since the header peek.
			if len(peekTypes) > 0 && !slices.Contains(peekTypes, sdr.RecordHeader.RecordType) {
				continue
			}
			if !yield(sdr, nil) {
				return
			}
		}
	}
}

// GetSDREnhanced reads a record and samples it if it is Full or Compact.
func (c *Client) GetSDREnhanced(ctx context.Context, recordID uint16) (*types.SDR, error) {
	sdr, err := c.GetSDRParsed(ctx, recordID)
	if err != nil {
		return nil, err
	}
	return sdr, c.enhanceSDR(ctx, sdr)
}

// findSensorSDR returns the first matching record without sampling the sensor.
// A nil record with no error means the repository had no match.
func (c *Client) findSensorSDR(ctx context.Context, match func(*types.SDR) bool) (*types.SDR, error) {
	for sdr, err := range c.walkSDRs(ctx) {
		if err != nil {
			return nil, err
		}
		switch sdr.RecordHeader.RecordType {
		case types.SDRRecordTypeFullSensor, types.SDRRecordTypeCompactSensor, types.SDRRecordTypeEventOnly:
			if match(sdr) {
				return sdr, nil
			}
		}
	}
	return nil, nil
}

func (c *Client) getSDRBySensorIDRaw(ctx context.Context, sensorNumber uint8) (*types.SDR, error) {
	sdr, err := c.findSensorSDR(ctx, func(sdr *types.SDR) bool {
		return uint8(sdr.SensorNumber()) == sensorNumber
	})
	if err == nil && sdr == nil {
		return nil, fmt.Errorf("not found SDR for sensor id (%#0x)", sensorNumber)
	}
	return sdr, err
}

func (c *Client) getSDRBySensorNameRaw(ctx context.Context, sensorName string) (*types.SDR, error) {
	sdr, err := c.findSensorSDR(ctx, func(sdr *types.SDR) bool {
		return sdr.SensorName() == sensorName
	})
	if err == nil && sdr == nil {
		return nil, fmt.Errorf("not found SDR for sensor name (%s)", sensorName)
	}
	return sdr, err
}

func (c *Client) GetSDRBySensorID(ctx context.Context, sensorNumber uint8) (*types.SDR, error) {
	sdr, err := c.getSDRBySensorIDRaw(ctx, sensorNumber)
	if err != nil {
		return nil, err
	}
	return sdr, c.enhanceSDR(ctx, sdr)
}

func (c *Client) GetSDRBySensorName(ctx context.Context, sensorName string) (*types.SDR, error) {
	sdr, err := c.getSDRBySensorNameRaw(ctx, sensorName)
	if err != nil {
		return nil, err
	}
	return sdr, c.enhanceSDR(ctx, sdr)
}

// GetSDRs fetches the SDR records with the specified RecordTypes.
// The parameter is a slice of SDRRecordType used as filter.
// Empty means to get all SDR records.
//
// Full and Compact records report SensorStatus "N/A" for unavailable
// readings. ReadingError identifies sampling or conversion factor failures.
// Prefer GetSDRsRaw when only record metadata is needed (e.g. FRU enumeration).
func (c *Client) GetSDRs(ctx context.Context, recordTypes ...types.SDRRecordType) ([]*types.SDR, error) {
	return collectSDRs(c.enhancedSDRs(ctx, recordTypes...))
}

func collectSDRs(records iter.Seq2[*types.SDR, error]) ([]*types.SDR, error) {
	out := make([]*types.SDR, 0)
	for sdr, err := range records {
		if err != nil {
			return nil, err
		}
		out = append(out, sdr)
	}
	return out, nil
}

func (c *Client) enhancedSDRs(ctx context.Context, recordTypes ...types.SDRRecordType) iter.Seq2[*types.SDR, error] {
	return func(yield func(*types.SDR, error) bool) {
		for sdr, err := range c.walkSDRs(ctx) {
			if err != nil {
				yield(nil, err)
				return
			}
			if len(recordTypes) > 0 && !slices.Contains(recordTypes, sdr.RecordHeader.RecordType) {
				continue
			}
			if err := c.enhanceSDR(ctx, sdr); err != nil {
				yield(nil, err)
				return
			}
			if !yield(sdr, nil) {
				return
			}
		}
	}
}

// GetSDRsRaw is like GetSDRs but does not enhance sensor readings.
// When recordTypes is non-empty, non-matching records are skipped with a
// header-only Get SDR peek (ipmitool fru print style), avoiding full-body
// fetches and Get Sensor Reading for unrelated sensors.
func (c *Client) GetSDRsRaw(ctx context.Context, recordTypes ...types.SDRRecordType) ([]*types.SDR, error) {
	return collectSDRs(c.walkSDRs(ctx, recordTypes...))
}

func (c *Client) GetSDRsStream(ctx context.Context, recordTypes ...types.SDRRecordType) iter.Seq[*types.Result[types.SDR]] {
	return func(yield func(*types.Result[types.SDR]) bool) {
		for sdr, err := range c.enhancedSDRs(ctx, recordTypes...) {
			if err != nil {
				if ctx.Err() == nil {
					yield(&types.Result[types.SDR]{Err: err})
				}
				return
			}
			if !yield(&types.Result[types.SDR]{Ok: sdr}) {
				return
			}
		}
	}
}

// GetSDRsMap groups enhanced Full and Compact records by generator and sensor number.
func (c *Client) GetSDRsMap(ctx context.Context) (types.SDRMapBySensorNumber, error) {
	return indexSDRs(c.enhancedSDRs(ctx))
}

// GetSDRsMapRaw builds the same index without sampling sensors, for example
// when resolving names in the system event log.
func (c *Client) GetSDRsMapRaw(ctx context.Context) (types.SDRMapBySensorNumber, error) {
	return indexSDRs(c.walkSDRs(ctx))
}

func indexSDRs(records iter.Seq2[*types.SDR, error]) (types.SDRMapBySensorNumber, error) {
	out := make(types.SDRMapBySensorNumber)
	for sdr, err := range records {
		if err != nil {
			return nil, err
		}
		var generator types.GeneratorID
		switch sdr.RecordHeader.RecordType {
		case types.SDRRecordTypeFullSensor:
			generator = sdr.Full.GeneratorID
		case types.SDRRecordTypeCompactSensor:
			generator = sdr.Compact.GeneratorID
		default:
			continue
		}
		if out[generator] == nil {
			out[generator] = make(map[types.SensorNumber]*types.SDR)
		}
		out[generator][sdr.SensorNumber()] = sdr
	}
	return out, nil
}

// enhanceSDR fills live sensor reading data into a Full or Compact SDR record.
func (c *Client) enhanceSDR(ctx context.Context, sdr *types.SDR) error {
	if sdr == nil {
		return nil
	}
	if sdr.RecordHeader.RecordType != types.SDRRecordTypeFullSensor &&
		sdr.RecordHeader.RecordType != types.SDRRecordTypeCompactSensor {
		return nil
	}
	meta, err := sdr.SensorMeta()
	if err != nil {
		return err
	}
	reading, err := c.GetSensorReadingConverted(ctx, meta)
	if err != nil && !recoverableSensorError(ctx, err) {
		return fmt.Errorf("enhance SDR record %#04x: %w", sdr.RecordHeader.RecordID, err)
	}
	switch sdr.RecordHeader.RecordType {
	case types.SDRRecordTypeFullSensor:
		sdr.Full.SensorValue = reading.Value
		sdr.Full.SensorStatus = reading.StatusFor(meta)
		sdr.Full.ReadingError = err
	case types.SDRRecordTypeCompactSensor:
		sdr.Compact.SensorValue = reading.Value
		sdr.Compact.SensorStatus = reading.StatusFor(meta)
		sdr.Compact.ReadingError = err
	}
	return nil
}
