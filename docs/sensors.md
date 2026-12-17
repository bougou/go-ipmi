# Sensors and SDRs

## How a sensor relates to its SDR

A sensor measures a value or reports a state. Its Sensor Data Record (SDR)
describes the sensor and tells you how to interpret its readings.

For example, the SDR for a temperature sensor gives you its name, sensor
number and units. To get the current temperature, the client reads the
sensor and uses the conversion factors from the SDR to interpret the result.

In Go, `types.Sensor` combines the description and the reading by embedding
two structs.

- `SensorMeta` holds the information the client extracts from the SDR.
- `SensorReading` holds the value and status from a single reading.

You can reuse the same `SensorMeta` for each new reading until the SDR changes.

## Choosing a sensor API

The table shows what each method requests from the BMC. For SDR lookups,
the client requests readings only for Full and Compact records. Extra
details can include thresholds, hysteresis or event status.

| API | Fetches SDRs | Current reading | Extra details |
| --- | :---: | :---: | :---: |
| `GetSDRParsed` | ✓ | | |
| `GetSDRsRaw` | ✓ | | |
| `GetSDRsMapRaw` | ✓ | | |
| `GetSensorMetadata` | ✓ | | |
| `GetSensorReading` | | ✓ | |
| `GetSensorReadingConverted` | | ✓ | |
| `GetSDREnhanced` | ✓ | ✓ | |
| `GetSDRBySensorID` | ✓ | ✓ | |
| `GetSDRBySensorName` | ✓ | ✓ | |
| `GetSDRs` | ✓ | ✓ | |
| `GetSDRsMap` | ✓ | ✓ | |
| `GetSensorFromSDR` | | ✓ | ✓ |
| `GetSensorByID` | ✓ | ✓ | ✓ |
| `GetSensorByName` | ✓ | ✓ | ✓ |
| `GetSensors` | ✓ | ✓ | ✓ |
| `GetSensorsAny` | ✓ | ✓ | ✓ |

### Looking up one sensor

The **record ID** identifies the SDR, while the **sensor number** identifies
the sensor on its controller. For example, suppose record 42 describes
temperature sensor 7.

- `GetSDRParsed(ctx, 42)` returns the SDR.
- `GetSDREnhanced(ctx, 42)` returns the SDR with the current reading and status.
- `GetSDRBySensorID(ctx, 7)` returns the same SDR with the current reading
  and status, using the sensor number to find the record.
- `GetSensorByID(ctx, 7)` returns the sensor with its current reading and
  any available details.

If you know the sensor's name, use `GetSDRBySensorName` to get the record
or `GetSensorByName` to get the sensor. If you already have the SDR,
`GetSensorFromSDR` skips the lookup and takes a fresh reading.

### Getting a list or a map of SDRs

- `GetSDRs` returns a list of all SDRs by default. You can also specify
  which record types to retrieve.
- `GetSDRsMap` returns a map containing only Full and Compact SDRs, indexed
  by generator ID and sensor number.

Both `GetSDRs` and `GetSDRsMap` send additional requests to the BMC to get
the current readings for Full and Compact records.

If you only need the SDR data without the current readings, use
`GetSDRsRaw` for a list or `GetSDRsMapRaw` for a map.

### Filtering sensors

- `GetSensors` returns sensors that match all the filters you supply.
- `GetSensorsAny` returns sensors that match at least one filter.

Both `GetSensors` and `GetSensorsAny` read the sensors before applying the
filters, so you can filter on the current reading as well as the sensor type.

If you only want to read temperature sensors, you can filter by type
before taking any readings. Call `GetSensorMetadata` once, keep the entries
whose `SensorType` is `types.SensorTypeTemperature`, and pass each one to
`GetSensorReadingConverted` whenever you need a new reading.

### When a request fails

If a reading times out or the BMC returns completion code `0xFF`
(unspecified error), `GetSensorByID` and `GetSensorByName` still return the
sensor with a nil error. `GetSensors` and `GetSensorsAny` also keep the sensor
and continue with the next one.

- `ReadingError` tells you why the client couldn't read or convert the
  measurement. For example, `sensor get` shows the sensor name and `N/A`
  for the reading after a timeout.
- `DetailError` tells you which extra request failed. If the BMC rejects
  a threshold request, you can still use a valid temperature reading.

`GetSensorReadingConverted` and `GetSensorFromSDR` return reading errors
directly. All of these methods stop if the caller cancels the operation,
its deadline expires or the BMC reports insufficient privileges.

## Raw and Value

For an analog sensor, `Raw` is the byte the BMC reports and `Value` is the
measurement in the sensor's units. For example, if each count represents
0.5 °C and the offset is zero, a `Raw` reading of 48 gives a `Value` of 24 °C.

- `GetSensorReading(ctx, number)` returns the raw byte and status flags
  reported by the BMC.
- `GetSensorReadingConverted(ctx, meta)` uses the sensor metadata to convert
  the raw byte and returns both `Raw` and `Value` in a `types.SensorReading`.

Both methods request a fresh reading. `GetSensorReadingConverted` takes
`SensorMeta` because the sensor number alone doesn't tell the client how
to convert the raw byte. For nonlinear sensors, the client may also need
to ask the BMC for conversion factors specific to that reading.

You can get `meta` from `GetSensorMetadata` or call `sdr.SensorMeta()` on a
Full or Compact SDR. Reuse it across readings to avoid looking up the SDR
each time. Even when the request succeeds, the BMC can flag a reading as
unavailable. Check `IsReadingValid()` before using `Value`, since zero can
be a valid measurement.

```go
reading, err := c.GetSensorReadingConverted(ctx, meta)
if err != nil {
    return err
}
if reading.IsReadingValid() {
    fmt.Printf("%s: %d → %.2f %s\n", meta.Name, reading.Raw, reading.Value, meta.SensorUnit)
}
```

For a discrete sensor, check `reading.ActiveStates` to see which states
are currently active.

See [known limitations](sensor-follow-ups.md) for nonlinear thresholds
and systems with multiple IPMB channels.
