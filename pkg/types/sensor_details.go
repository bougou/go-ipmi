package types

// SensorThresholdValue is one threshold returned by Get Sensor Thresholds.
// Available distinguishes a readable zero from an absent value.
type SensorThresholdValue struct {
	Available bool
	Raw       uint8
	Value     float64
}

// SensorThresholds holds one successful response, even if no threshold is readable.
type SensorThresholds struct {
	LNC SensorThresholdValue
	LCR SensorThresholdValue
	LNR SensorThresholdValue
	UNC SensorThresholdValue
	UCR SensorThresholdValue
	UNR SensorThresholdValue
}

// Get returns the requested threshold and whether its value can be used.
// A nil receiver means no successful threshold query.
func (t *SensorThresholds) Get(typ SensorThresholdType) (SensorThresholdValue, bool) {
	var v SensorThresholdValue
	if t == nil {
		return v, false
	}
	switch typ {
	case SensorThresholdType_LNC:
		v = t.LNC
	case SensorThresholdType_LCR:
		v = t.LCR
	case SensorThresholdType_LNR:
		v = t.LNR
	case SensorThresholdType_UNC:
		v = t.UNC
	case SensorThresholdType_UCR:
		v = t.UCR
	case SensorThresholdType_UNR:
		v = t.UNR
	}
	return v, v.Available
}

// SensorHysteresis contains the raw and converted hysteresis values.
type SensorHysteresis struct {
	PositiveRaw uint8
	NegativeRaw uint8
	Positive    float64
	Negative    float64
}

// SensorEventStatus records events reported by Get Sensor Event Status.
// Current discrete states are in SensorReading.ActiveStates.
type SensorEventStatus struct {
	Occurred SensorEvents
}
