package users

import "testing"

func TestGetUsr(t *testing.T) {
	u, err := GetUsr(1)
	if err != nil || u.Name != "ada" {
		t.Fatalf("got %v %v", u, err)
	}
	if _, err := GetUsr(9); err == nil {
		t.Fatal("want error")
	}
}
