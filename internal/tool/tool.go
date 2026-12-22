// Package tool is what one tool looks like to the model that may call it, the
// same for everything Axon can do from voice or phone.
package tool

import "encoding/json"

// Def describes a tool.
type Def struct {
	Name        string
	Description string
	Parameters  map[string]any // JSON Schema of the arguments
}

// MarshalJSON writes the form the model providers read.
func (d Def) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"type": "function", "function": map[string]any{
		"name": d.Name, "description": d.Description, "parameters": d.Parameters,
	}})
}
