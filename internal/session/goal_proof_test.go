package session

import "testing"

func TestExpectIgnoresWhitespaceAndCase(t *testing.T) {
	if !outputHas("ok  \texample.com/shop/cart\t0.5s", "ok example.com/shop/cart") {
		t.Fatal("whitespace difference should still match")
	}
	if !outputHas("Ran 5 tests\n\nOK", "ran 5 tests ok") {
		t.Fatal("case and newlines should still match")
	}
	if outputHas("FAIL example.com/shop", "ok example.com/shop") {
		t.Fatal("different words must not match")
	}
}
