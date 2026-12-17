package client

import (
	"context"
	"os"
	"strings"
	"testing"

	jsonrender "github.com/bougou/go-ipmi/pkg/render/json"
	"github.com/bougou/go-ipmi/pkg/types"
)

// Exercise the same renderers used by sensor list and sensor get.
func TestSensorCLIOutput(t *testing.T) {
	c, _ := newOpenTestClient(t)
	full := &types.SDRFull{
		SensorNumber: 7, GeneratorID: 0x20, SensorType: types.SensorTypeTemperature,
		SensorEventReadingType: types.EventReadingTypeThreshold,
		SensorUnit:             types.SensorUnit{BaseUnit: types.SensorUnitType_DegreesC},
		IDStringTypeLength:     0xc3, IDStringBytes: []byte("CPU"),
		ReadingFactors: types.ReadingFactors{M: 1},
	}
	full.Mask.Threshold.UNC.High_Assert = true
	full.Mask.Threshold.UNC.High_Deassert = true
	b := &sensorBackend{record: full.Pack(1), reading: []byte{0, 0, 0xc0}, thresholds: []byte{0, 8, 0, 0, 0, 80, 0, 0}}
	c.openipmi.backend = b
	valid, err := c.GetSensorByID(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	b.reading = []byte{0xcb}
	missing, err := c.GetSensorByID(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{
		"sensor_list.txt":  types.FormatSensors(false, valid, missing),
		"sensor_list.json": types.FormatSensorsWith(jsonrender.Renderer{}, true, valid, missing),
		"sensor_get.txt":   valid.String(),
	} {
		path := "testdata/" + name
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s changed:\n%s", name, got)
		}
	}
}

func TestSensorGetShowsUnavailableReading(t *testing.T) {
	c, _ := newOpenTestClient(t)
	full := &types.SDRFull{SensorNumber: 7, IDStringTypeLength: 0xc3, IDStringBytes: []byte("CPU")}
	b := &sensorBackend{record: full.Pack(1), reading: []byte{0xff}}
	c.openipmi.backend = b
	s, err := c.GetSensorByName(context.Background(), "CPU")
	if err != nil {
		t.Fatal(err)
	}
	out := s.String()
	for _, line := range []string{
		"Sensor ID             : CPU (0x07)",
		"Sensor Reading (raw) : N/A",
		"Sensor Value         : N/A",
		"Sensor Status        : N/A",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("missing %q in sensor get output:\n%s", line, out)
		}
	}
	if len(b.requests) != 1 || b.requests[0].Cmd != types.CommandGetSensorReading.ID {
		t.Errorf("expected only a reading request after the lookup, got %v", b.requests)
	}
}
