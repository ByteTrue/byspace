// A loopback listener for service health and process cleanup tests.
package main

import (
	"net"
	"os"
	"time"
)

func main() {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", os.Getenv("BYSPACE_PORT")))
	if err != nil {
		panic(err)
	}
	defer listener.Close()
	time.Sleep(90 * time.Second)
}
