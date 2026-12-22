package tool

import (
	"encoding/json"
	"testing"
)

func TestAToolIsWrittenAsProvidersReadIt(t *testing.T) {
	b, err := json.Marshal([]Def{{Name: "n", Description: "d", Parameters: map[string]any{"type": "object"}}})
	want := `[{"function":{"description":"d","name":"n","parameters":{"type":"object"}},"type":"function"}]`
	if err != nil || string(b) != want {
		t.Fatalf("%s %v", b, err)
	}
}
