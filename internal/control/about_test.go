package control

import "testing"

func TestWhatWorkIsAbout(t *testing.T) {
	for _, x := range []struct {
		said, project, cwd string
		want               bool
	}{
		{"my shop", "my-shop", "", true},
		{"my shop", "", "/home/me/MyShop/", true},
		{"my shop", "", `C:\Users\me\my-shop`, true},
		{"shop", "my-shop", "/home/shop/my-shop", false},
		{"", "", "", false},
		{"?", "!", "/", false},
	} {
		if got := About(x.said, x.project, x.cwd); got != x.want {
			t.Errorf("%q about %q in %q: %v", x.said, x.project, x.cwd, got)
		}
	}
}
