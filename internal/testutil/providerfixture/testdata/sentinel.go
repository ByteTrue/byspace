package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// This executable never starts a provider. It records discovery attempts and exits.
func main() {
	file, err := os.OpenFile(os.Getenv("BYSPACE_PROVIDER_SENTINEL_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	if err := json.NewEncoder(file).Encode(os.Args[1:]); err != nil {
		panic(err)
	}
	_ = file.Close()
	fmt.Println("2.0.10")
}
