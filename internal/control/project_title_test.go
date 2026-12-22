package control

import "testing"

func TestProjectInATitle(t *testing.T) {
	list := []Project{{Name: "shop", Path: "/a/shop"}, {Name: "shop-admin", Path: "/a/shop-admin"}, {Name: "notes", Path: "/a/notes"}, {Name: "notes", Path: "/b/notes"}, {Name: "çiçek", Path: "/a/çiçek"}}
	for title, want := range map[string]string{
		"style.css - shop - Visual Studio Code": "/a/shop",
		"ali@pc: ~/a/Shop":                      "/a/shop",
		"main.go - shop-admin":                  "/a/shop-admin",
		"index.html — çiçek":                    "/a/çiçek",
		"shop.css - Editor":                     "",
		"workshop plan":                         "",
		"todo.md - notes":                       "", // two of that name
		"":                                      "",
	} {
		if p, ok := ProjectIn(title, list); ok != (want != "") || ok && p.Path != want {
			t.Errorf("%q is %q, %v; want %q", title, p.Path, ok, want)
		}
	}
}
