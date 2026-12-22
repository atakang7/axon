package axon

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

func TestLookOnlyLeavesNothingThatChanges(t *testing.T) {
	a, err := New(Config{Model: funcModel{}, SystemPrompt: "test", Cwd: t.TempDir(), Tools: []Tool{{Name: "deploy", Schema: map[string]any{"type": "object"}, Fn: func(context.Context, json.RawMessage) (string, error) { return "", nil }}}})
	if err != nil {
		t.Fatal(err)
	}
	names := func() (all []string) {
		for _, tool := range a.tools {
			all = append(all, tool.Name)
		}
		slices.Sort(all)
		return all
	}
	before := names()
	a.LookOnly(true)
	want := []string{"glob", "grep", "read_file", "view_image"}
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("left with %v, want %v", got, want)
	}
	a.Reset()
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("a new conversation gave back %v", got)
	}
	a.LookOnly(false)
	if got := names(); !slices.Equal(got, before) {
		t.Errorf("got back %v, want %v", got, before)
	}
}
