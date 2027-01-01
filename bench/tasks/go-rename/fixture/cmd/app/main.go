package main

import (
	"fmt"
	"os"

	"example.com/app/users"
)

func main() {
	u, err := users.GetUsr(2)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println(u.Name, users.Greeting(1))
}
