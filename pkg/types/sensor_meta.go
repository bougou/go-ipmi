package types

import (
	"fmt"
	"strings"
)

// SensorKey identifies a sensor within a repository. Sensor numbers can
// repeat across owners or LUNs.
type SensorKey struct {
	GeneratorID GeneratorID
	Number      SensorNumber
}

// SensorMeta contains only SDR metadata. It can be reused across samples
// until the underlying record changes.
type SensorMeta struct {
	RecordID      uint16
	SDRRecordType SDRRecordType
	GeneratorID   GeneratorID
	Number        uint8
	Name          string

	SensorType           SensorType
	EventReadingType     EventReadingType
	SensorUnit           SensorUnit
	HasAnalogReading     bool
	EntityID             EntityID
	EntityInstance       EntityInstance
	SensorInitialization SensorInitialization
	SensorCapabilities   SensorCapabilities

	LinearizationFunc LinearizationFunc
	SDRReadingFactors ReadingFactors
	ThresholdMask     Mask_Thresholds
	DiscreteMask      Mask_Discrete
}

func (meta SensorMeta) Key() SensorKey {
	return SensorKey{GeneratorID: meta.GeneratorID, Number: SensorNumber(meta.Number)}
}

func (meta SensorMeta) IsThreshold() bool { return meta.EventReadingType.IsThreshold() }
func (meta SensorMeta) IsDiscrete() bool {
	return meta.EventReadingType.SensorClass() == SensorClassDiscrete
}

// IsThresholdReadable reports what the SDR advertises, independently of a live query.
func (meta SensorMeta) IsThresholdReadable(typ SensorThresholdType) bool {
	return meta.IsThreshold() && meta.ThresholdMask.IsThresholdReadable(typ)
}

// SensorMeta extracts a Full or Compact sensor definition without using live
// readings or retaining references to the SDR.
func (sdr *SDR) SensorMeta() (SensorMeta, error) {
	if sdr == nil || sdr.RecordHeader == nil {
		return SensorMeta{}, fmt.Errorf("missing SDR header")
	}
	meta := SensorMeta{RecordID: sdr.RecordHeader.RecordID, SDRRecordType: sdr.RecordHeader.RecordType}
	switch meta.SDRRecordType {
	case SDRRecordTypeFullSensor:
		f := sdr.Full
		if f == nil {
			return SensorMeta{}, fmt.Errorf("missing Full sensor data for SDR %#04x", meta.RecordID)
		}
		meta.GeneratorID = f.GeneratorID
		meta.SensorUnit = f.SensorUnit
		meta.SensorType = f.SensorType
		meta.EventReadingType = f.SensorEventReadingType
		meta.SensorInitialization = f.SensorInitialization
		meta.SensorCapabilities = f.SensorCapabilities
		meta.EntityID = f.SensorEntityID
		meta.EntityInstance = f.SensorEntityInstance
		meta.ThresholdMask = f.Mask.Threshold
		meta.DiscreteMask = f.Mask.Discrete
		meta.HasAnalogReading = f.HasAnalogReading()
		meta.LinearizationFunc = f.LinearizationFunc
		meta.SDRReadingFactors = f.ReadingFactors
	case SDRRecordTypeCompactSensor:
		c := sdr.Compact
		if c == nil {
			return SensorMeta{}, fmt.Errorf("missing Compact sensor data for SDR %#04x", meta.RecordID)
		}
		meta.GeneratorID = c.GeneratorID
		meta.SensorUnit = c.SensorUnit
		meta.SensorType = c.SensorType
		meta.EventReadingType = c.SensorEventReadingType
		meta.SensorInitialization = c.SensorInitialization
		meta.SensorCapabilities = c.SensorCapabilities
		meta.EntityID = c.SensorEntityID
		meta.EntityInstance = c.SensorEntityInstance
		meta.ThresholdMask = c.Mask.Threshold
		meta.DiscreteMask = c.Mask.Discrete
	default:
		return SensorMeta{}, fmt.Errorf("no live sensor for %s record", meta.SDRRecordType)
	}
	meta.Number = uint8(sdr.SensorNumber())
	meta.Name = strings.TrimSpace(sdr.SensorName())
	return meta, nil
}
