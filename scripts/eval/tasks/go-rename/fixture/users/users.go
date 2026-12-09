package users

import "fmt"

// User is an account.
type User struct {
	ID   int
	Name string
}

var store = map[int]User{1: {1, "ada"}, 2: {2, "linus"}}

// GetUsr returns the user with id, or an error.
func GetUsr(id int) (User, error) {
	u, ok := store[id]
	if !ok {
		return User{}, fmt.Errorf("user %d not found", id)
	}
	return u, nil
}

// Greeting says hello to the user with id.
func Greeting(id int) string {
	u, err := GetUsr(id)
	if err != nil {
		return "hello, stranger"
	}
	return "hello, " + u.Name
}
