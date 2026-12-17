package types

import (
	"fmt"
	"strings"
)

// 43.2 SDR Type 02h, Compact Sensor Record
//
// The Compact sensor record saves space, but has limitations in the sensors it can describe.
type SDRCompact struct {
	//
	// Record KEY
	//

	GeneratorID  GeneratorID
	SensorNumber SensorNumber

	//
	// RECORD BODY
	//

	SensorEntityID       EntityID
	SensorEntityInstance EntityInstance
	// 0b = treat entity as a physical entity per Entity ID table
	// 1b = treat entity as a logical container entity. For example, if this bit is set,
	// and the Entity ID is "Processor", the container entity would be considered
	// to represent a logical "Processor Group" rather than a physical processor.
	// This bit is typically used in conjunction with an Entity Association record.
	SensorEntityIsLogical bool

	SensorInitialization SensorInitialization

	SensorCapabilities SensorCapabilities

	SensorType             SensorType
	SensorEventReadingType EventReadingType

	Mask Mask

	SensorUnit SensorUnit

	// SensorValue is not stored in SDR intrinsically, this field is set by `enhanceSDR`
	// It is fetched by IPMI command GetSensorReading and aligned/converted to SensorUnit based.
	SensorValue float64

	// SensorStatus is not stored in SDR intrinsically, this field is set by `enhanceSDR`
	SensorStatus string

	// ReadingError retains a reading or required conversion factor error on an enhanced record.
	ReadingError error `json:"-"`

	// Sensor Record Sharing / Sensor Direction (v2.0§43.2 Table 43-2, bytes 24–25).
	// Packed as a 2-byte bitfield; see packSensorRecordSharing.
	SensorDirection                uint8 // [7:6] of byte 1: 00b=unspecified, 01b=input, 10b=output
	IDStringInstanceModifierType   uint8 // [5:4] of byte 1: 00b=numeric, 01b=alpha
	ShareCount                     uint8 // [3:0] of byte 1
	EntityInstanceSharing          bool  // bit 7 of byte 2
	IDStringInstanceModifierOffset uint8 // [6:0] of byte 2

	// Positive hysteresis is defined as the unsigned number of counts that are
	// subtracted from the raw threshold values to create the "re-arm" point for all
	// positive-going thresholds on the sensor. 0 indicates that there is no hysteresis on
	// positive-going thresholds for this sensor. Hysteresis values are given as raw
	// counts. That is, to find the degree of hysteresis in units, the value must be
	// converted using the "y=Mx+B" formula.
	//
	// compact SDR can have pos/neg hysteresis, but they cannot be analog!
	PositiveHysteresisRaw uint8

	// Negative hysteresis is defined as the unsigned number of counts that are added
	// to the raw threshold value to create the "re-arm" point for all negative-going
	// thresholds on the sensor. 0 indicates that there is no hysteresis on negative-going
	// thresholds for this sensor.
	//
	// compact SDR can have pos/neg hysteresis, but they cannot be analog!
	NegativeHysteresisRaw uint8

	IDStringTypeLength TypeLength // Sensor ID String Type/Length Code
	IDStringBytes      []byte     // Sensor ID String bytes.
}

func (compact *SDRCompact) String() string {

	return "" +
		fmt.Sprintf("Sensor ID              : %s (%#02x)\n", compact.IDStringBytes, compact.SensorNumber) +
		fmt.Sprintf("Generator ID           : %#04x (%s)\n", uint16(compact.GeneratorID), compact.GeneratorID.String()) +
		fmt.Sprintf("Entity ID              : %d.%d (%s)\n", uint8(compact.SensorEntityID), uint8(compact.SensorEntityInstance), compact.SensorEntityID.String()) +
		fmt.Sprintf("Sensor Type            : %s (%#02x) (%s)\n", compact.SensorType.String(), uint8(compact.SensorType), compact.SensorEventReadingType.SensorClass()) +
		"Sensor Reading         : " + formatSDRReading(compact.SensorStatus, "%.3f %s", compact.SensorValue, compact.SensorUnit) + "\n" +
		fmt.Sprintf("Sensor Status          : %s\n", compact.SensorStatus) +
		fmt.Sprintf("Sensor Initialization  :%s", "\n") +
		fmt.Sprintf("  Settable             : %v\n", compact.SensorInitialization.Settable) +
		fmt.Sprintf("  Scanning             : %v\n", compact.SensorInitialization.InitScanning) +
		fmt.Sprintf("  Events               : %v\n", compact.SensorInitialization.InitEvents) +
		fmt.Sprintf("  Hysteresis           : %v\n", compact.SensorInitialization.InitHysteresis) +
		fmt.Sprintf("  Sensor Type          : %v\n", compact.SensorInitialization.InitSensorType) +
		fmt.Sprintf("Default State          :%s", "\n") +
		fmt.Sprintf("    Event Generation   : %s\n", FormatBool(compact.SensorInitialization.EventGenerationEnabled, "enabled", "disabled")) +
		fmt.Sprintf("    Scanning           : %s\n", FormatBool(compact.SensorInitialization.SensorScanningEnabled, "enabled", "disabled")) +
		fmt.Sprintf("Sensor Capabilities    :%s", "\n") +
		fmt.Sprintf("  Auto Re-arm          : %s\n", FormatBool(compact.SensorCapabilities.AutoRearm, "yes(auto)", "no(manual)")) +
		fmt.Sprintf("  Hysteresis Support   : %s\n", compact.SensorCapabilities.HysteresisAccess.String()) +
		fmt.Sprintf("  Threshold Access     : %s\n", compact.SensorCapabilities.ThresholdAccess) +
		fmt.Sprintf("  Ev Message Control   : %s\n", compact.SensorCapabilities.EventMessageControl) +
		fmt.Sprintf("Mask                   :%s", "\n") +
		fmt.Sprintf("  Readable Thresholds  : %s\n", strings.Join(compact.Mask.ReadableThresholds().Strings(), " ")) +
		fmt.Sprintf("  Settable Thresholds  : %s\n", strings.Join(compact.Mask.SettableThresholds().Strings(), " ")) +
		fmt.Sprintf("  Threshold Read Mask  : %s\n", strings.Join(compact.Mask.StatusReturnedThresholds().Strings(), " ")) +
		fmt.Sprintf("  Assertions Enabled   : %s\n", strings.Join(compact.Mask.SupportedThresholdEvents().FilterAssert().Strings(), " ")) +
		fmt.Sprintf("  Deassertions Enabled : %s\n", strings.Join(compact.Mask.SupportedThresholdEvents().FilterDeassert().Strings(), " ")) +
		fmt.Sprintf("Positive Hysteresis    : %#02x\n", compact.PositiveHysteresisRaw) +
		fmt.Sprintf("Negative Hysteresis    : %#02x\n", compact.NegativeHysteresisRaw)

	//  Assertions Enabled    : Critical Interrupt
	//                          [PCI PERR]
	//                          [PCI SERR]
	//                          [Bus Correctable error]
	//                          [Bus Uncorrectable error]
	//                          [Bus Fatal Error]
	//  Deassertions Enabled  : Critical Interrupt
	//                          [PCI PERR]
	//                          [PCI SERR]
	//                          [Bus Correctable error]
	//                          [Bus Uncorrectable error]
	//                          [Bus Fatal Error]
	//  OEM                   : 0
}

func (record *SDRCompact) PositiveHysteresis() (raw uint8, valid bool) {
	raw = record.PositiveHysteresisRaw
	if raw == 0x00 || raw == 0xff {
		valid = false
	} else {
		valid = true
	}
	return
}

func (record *SDRCompact) NegativeHysteresis() (raw uint8, valid bool) {
	raw = record.NegativeHysteresisRaw
	if raw == 0x00 || raw == 0xff {
		valid = false
	} else {
		valid = true
	}
	return
}

func parseSDRCompactSensor(data []byte, sdr *SDR) error {
	const SDRCompactSensorMinSize int = 32 // plus the ID String Bytes (optional 16 bytes maximum)

	minSize := SDRCompactSensorMinSize
	if len(data) < minSize {
		return ErrNotEnoughDataWith("sdr (compact sensor) min size", len(data), minSize)
	}

	s := &SDRCompact{}
	sdr.Compact = s

	generatorID, _, _ := UnpackUint16L(data, 5)
	s.GeneratorID = GeneratorID(generatorID)

	sensorNumber, _, _ := UnpackUint8(data, 7)
	s.SensorNumber = SensorNumber(sensorNumber)

	b8, _, _ := UnpackUint8(data, 8)
	s.SensorEntityID = EntityID(b8)

	b9, _, _ := UnpackUint8(data, 9)
	s.SensorEntityInstance = EntityInstance(b9 & 0x7f)
	s.SensorEntityIsLogical = IsBit7Set(b9)

	b10, _, _ := UnpackUint8(data, 10)
	s.SensorInitialization = SensorInitialization{
		Settable:               IsBit7Set(b10),
		InitScanning:           IsBit6Set(b10),
		InitEvents:             IsBit5Set(b10),
		InitThresholds:         IsBit4Set(b10),
		InitHysteresis:         IsBit3Set(b10),
		InitSensorType:         IsBit2Set(b10),
		EventGenerationEnabled: IsBit1Set(b10),
		SensorScanningEnabled:  IsBit0Set(b10),
	}

	b11, _, _ := UnpackUint8(data, 11)
	s.SensorCapabilities = SensorCapabilities{
		IgnoreSensorIfNoEntity: IsBit7Set(b11),
		AutoRearm:              IsBit6Set(b11),
		HysteresisAccess:       SensorHysteresisAccess((b11 & 0x3f) >> 4),
		ThresholdAccess:        SensorThresholdAccess((b11 & 0x0f) >> 2),
		EventMessageControl:    SensorEventMessageControl(b11 & 0x03),
	}

	sensorType, _, _ := UnpackUint8(data, 12)
	s.SensorType = SensorType(sensorType)

	eventReadingType, _, _ := UnpackUint8(data, 13)
	s.SensorEventReadingType = EventReadingType(eventReadingType)

	mask := Mask{}
	b14, _, _ := UnpackUint16L(data, 14)
	b16, _, _ := UnpackUint16L(data, 16)
	b18, _, _ := UnpackUint16L(data, 18)
	mask.ParseAssertLower(b14)
	mask.ParseDeassertUpper(b16)
	mask.ParseReading(b18)
	s.Mask = mask

	b20, _, _ := UnpackUint8(data, 20)
	b21, _, _ := UnpackUint8(data, 21)
	b22, _, _ := UnpackUint8(data, 22)
	s.SensorUnit = SensorUnit{
		AnalogDataFormat: SensorAnalogUnitFormat((b20 & 0xc0) >> 6),
		RateUnit:         SensorRateUnit((b20 & 0x38) >> 3),
		ModifierRelation: SensorModifierRelation((b20 & 0x06) >> 1),
		Percentage:       IsBit0Set(b20),
		BaseUnit:         SensorUnitType(b21),
		ModifierUnit:     SensorUnitType(b22),
	}

	// v2.0§43.2 bytes 24–25: Sensor Record Sharing / Sensor Direction.
	b23, _, _ := UnpackUint8(data, 23)
	b24, _, _ := UnpackUint8(data, 24)
	s.SensorDirection, s.IDStringInstanceModifierType, s.ShareCount,
		s.EntityInstanceSharing, s.IDStringInstanceModifierOffset = unpackSensorRecordSharing(b23, b24)

	s.PositiveHysteresisRaw, _, _ = UnpackUint8(data, 25)
	s.NegativeHysteresisRaw, _, _ = UnpackUint8(data, 26)

	typeLength, _, _ := UnpackUint8(data, 31)
	s.IDStringTypeLength = TypeLength(typeLength)

	idStrLen := int(s.IDStringTypeLength.Length())
	if len(data) < minSize+idStrLen {
		return ErrNotEnoughDataWith("sdr (compact sensor)", len(data), minSize+idStrLen)
	}
	s.IDStringBytes, _, _ = UnpackBytes(data, minSize, idStrLen)
	return nil
}

// Pack encodes a Type 02h Compact Sensor record per v2.0§43.2.
func (s *SDRCompact) Pack(recordID uint16) []byte {
	body := make([]byte, 32)
	PackUint16L(uint16(s.GeneratorID), body, 0)
	body[2] = uint8(s.SensorNumber)
	body[3] = uint8(s.SensorEntityID)
	body[4] = packEntityInstanceByte(s.SensorEntityInstance, s.SensorEntityIsLogical)
	body[5] = packSensorInitializationByte(s.SensorInitialization)
	body[6] = packSensorCapabilitiesByte(s.SensorCapabilities)
	body[7] = uint8(s.SensorType)
	body[8] = uint8(s.SensorEventReadingType)

	PackUint16L(packMaskAssertLower(s.Mask), body, 9)
	PackUint16L(packMaskDeassertUpper(s.Mask), body, 11)
	PackUint16L(packMaskReading(s.Mask), body, 13)

	b20, b21, b22 := packSensorUnitByte(s.SensorUnit)
	body[15] = b20
	body[16] = b21
	body[17] = b22
	// v2.0§43.2 bytes 24–25 (body[18:20]): Sensor Record Sharing / Sensor Direction.
	body[18], body[19] = packSensorRecordSharing(
		s.SensorDirection, s.IDStringInstanceModifierType, s.ShareCount,
		s.EntityInstanceSharing, s.IDStringInstanceModifierOffset,
	)
	body[20] = s.PositiveHysteresisRaw
	body[21] = s.NegativeHysteresisRaw
	// body[22:25] reserved (00h) + OEM; left zero unless OEM is set later.

	id := packIDField(s.IDStringTypeLength, s.IDStringBytes)
	body = append(body[:26], id...)
	return packSDRWire(recordID, SDRRecordTypeCompactSensor, body)
}
