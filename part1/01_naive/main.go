package main

import (
	"errors"
	"fmt"
	"math/rand"
	"time"
)

func doSomethingUnreliable() error {
	if rand.Intn(10) < 7 {
		fmt.Println("Operation failed, retrying...")
		return errors.New("temporary failure")
	}
	fmt.Println("Operation succeeded!")
	return nil
}

func main() {
	rand.Seed(time.Now().UnixNano())

	var err error
	attempts := 0
	for {
		attempts++
		err = doSomethingUnreliable()
		if err == nil {
			break
		}
		if attempts >= 50 {
			break
		}
	}

	if err != nil {
		fmt.Printf("Failed after %d retries: %v\n", attempts, err)
	} else {
		fmt.Printf("Succeeded after %d attempts\n", attempts)
	}
}
