package main

import "testing"

func TestIsLocalBuild(t *testing.T) {
	for v, want := range map[string]bool{
		"dev":                                    true,
		"v2.17.16":                               false,
		"v2.17.16+dirty":                         true,
		"v2.17.17-0.20261213043352-812767a4c1de": true,
		"v2.17.17-0.20261213043352-812767a4c1de+dirty": true,
		"v0.0.0-20261213043352-812767a4c1de":           true,
	} {
		if isLocalBuild(v) != want {
			t.Errorf("isLocalBuild(%q) = %v", v, !want)
		}
	}
}
