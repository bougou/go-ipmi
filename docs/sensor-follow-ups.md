# Sensor follow-ups

## Convert nonlinear thresholds using their own raw values

For a nonlinear sensor, the conversion factors can change across the range
of readings. [`fillSensorThreshold`](../pkg/client/sensor_details.go) uses the
current reading's factors for all six thresholds. As a result, the displayed
threshold can change even when the BMC reports the same raw threshold.

For example, a simulated sensor uses a multiplier of 2 below 64 and 3 from
64 onward, with no offset or scaling. Its upper non-critical threshold
(UNC) stays at 80.

| Raw reading | Converted reading | Displayed UNC | Expected UNC |
| ---: | ---: | ---: | ---: |
| 48 | 96 | 160 | 240 |
| 72 | 216 | 240 | 240 |

Use `GetSensorReadingFactors` for each readable threshold's raw value.
Reuse factors when `NextReading` confirms that the same range covers another
value. See [IPMI v2.0](../specs/ipmi-spec-v2.0-2013.pdf), sections 35.5 and 36.2.

Add a regression test with both readings above. Check that UNC stays at 240,
the current reading keeps its own factors, and linear sensors need no extra
requests.

## Route IPMB requests over the channel in the SDR

[`sensorCommandContext`](../pkg/client/api_sensor_reading_converted.go)
uses the owner address and LUN from the generator ID.
[`openDestination`](../pkg/client/interface_system.go) still takes the channel
from the client settings. On a system with multiple IPMB channels, this can
send the request to a different controller.

For example, generator ID `0x322c` identifies address `0x2c`, LUN 2 and
channel 3. With the default OpenIPMI settings, the simulated backend received
the correct address and LUN on channel 0.

Pass the SDR channel through [`CommandContext`](../pkg/client/command_context.go)
for IPMB requests. Keep the configured channel for commands without a channel
override. Test two sensors with the same address, LUN and number on different
channels. Verify that readings, conversion factors and details all reach the
intended controller and that the next unrelated request uses the original
client settings.
