package settings

import (
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDurationYAML(t *testing.T) {
	type doc struct {
		D Duration `yaml:"d"`
	}

	cases := []struct {
		name string
		in   string
		want time.Duration
	}{
		{"go_duration", "d: 30s\n", 30 * time.Second},
		{"compound", "d: 1m30s\n", 90 * time.Second},
		{"bare_int", "d: 45\n", 45 * time.Second},
		{"bare_float", "d: 1.5\n", 1500 * time.Millisecond},
		{"zero", "d: 0\n", 0},
		{"empty_string", "d: \"\"\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got doc
			if err := yaml.Unmarshal([]byte(tc.in), &got); err != nil {
				t.Fatalf("unmarshal %q: %v", tc.in, err)
			}
			if got.D.Std() != tc.want {
				t.Fatalf("got %v, want %v", got.D.Std(), tc.want)
			}
		})
	}

	bad := []string{
		"d: -5s\n",
		"d: -3\n",
		"d: \"NaN\"\n",
		"d: \"Inf\"\n",
		"d: \"-Inf\"\n",
		"d: notaduration\n",
		"d: [1, 2]\n",
	}
	for _, in := range bad {
		var got doc
		if err := yaml.Unmarshal([]byte(in), &got); err == nil {
			t.Errorf("expected error for %q, got %v", in, got.D)
		}
	}

	// Round-trip marshal
	orig := doc{D: Duration(2 * time.Minute)}
	b, err := yaml.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round doc
	if err := yaml.Unmarshal(b, &round); err != nil {
		t.Fatalf("round-trip unmarshal: %v", err)
	}
	if round.D != orig.D {
		t.Fatalf("round-trip got %v, want %v", round.D, orig.D)
	}
}

func TestBytesYAML(t *testing.T) {
	type doc struct {
		B Bytes `yaml:"b"`
	}

	cases := []struct {
		name string
		in   string
		want Bytes
	}{
		{"plain", "b: 1024\n", 1024},
		{"bytes_suffix", "b: 512B\n", 512},
		{"kb_decimal", "b: 12KB\n", 12000},
		{"kib_binary", "b: 12KiB\n", 12 * 1024},
		{"k_binary", "b: 4k\n", 4 * 1024},
		{"mb_decimal", "b: 2MB\n", 2_000_000},
		{"mib_binary", "b: 2MiB\n", 2 << 20},
		{"gb_decimal", "b: 1GB\n", 1_000_000_000},
		{"gib_binary", "b: 1GiB\n", 1 << 30},
		{"spaces_and_case", "b: \" 1.5 mb \"\n", 1_500_000},
		{"empty", "b: \"\"\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got doc
			if err := yaml.Unmarshal([]byte(tc.in), &got); err != nil {
				t.Fatalf("unmarshal %q: %v", tc.in, err)
			}
			if got.B != tc.want {
				t.Fatalf("got %d, want %d", got.B, tc.want)
			}
		})
	}

	bad := []string{
		"b: -10\n",
		"b: -2MB\n",
		"b: NaNMB\n",
		"b: InfGB\n",
		"b: -InfKB\n",
		"b: nope\n",
		"b: [1]\n",
	}
	for _, in := range bad {
		var got doc
		if err := yaml.Unmarshal([]byte(in), &got); err == nil {
			t.Errorf("expected error for %q, got %v", in, got.B)
		}
	}

	if s := (Bytes(2 << 20)).String(); s != "2MiB" {
		t.Errorf("2MiB String = %q", s)
	}
	if s := (Bytes(4 << 10)).String(); s != "4KiB" {
		t.Errorf("4KiB String = %q", s)
	}
	if s := (Bytes(1500)).String(); s != "1500" {
		t.Errorf("1500 String = %q", s)
	}
	if got := (Bytes(42)).Int(); got != 42 {
		t.Errorf("Int = %d, want 42", got)
	}

	orig := doc{B: Bytes(8 << 20)}
	raw, err := yaml.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round doc
	if err := yaml.Unmarshal(raw, &round); err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	if round.B != orig.B {
		t.Fatalf("round-trip got %d, want %d", round.B, orig.B)
	}
}
