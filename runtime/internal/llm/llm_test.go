package llm

import (
	"testing"
)

func TestTokenEstimatorLearnsAndSharesFreeSuffix(t *testing.T) {
	e := NewTokenEstimator()
	if got := e.BytesPerToken("openai/gpt-4o"); got != DefaultBytesPerToken {
		t.Fatalf("initial = %v, want %v", got, DefaultBytesPerToken)
	}
	// 8000 bytes / 2000 tokens = 4.0 bytes/token.
	e.Observe("openai/gpt-4o:free", 8000, 2000)
	if got := e.BytesPerToken("openai/gpt-4o"); got != 4.0 {
		t.Fatalf("after observe = %v, want 4.0", got)
	}
	if tok := e.Tokens("openai/gpt-4o", 4000); tok != 1081 {
		t.Fatalf("Tokens(4000) = %d, want 1081", tok)
	}
}
