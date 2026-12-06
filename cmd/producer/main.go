// Command producer is the KairoKube Producer: sends messages to RabbitMQ at a configurable rate.
//
// See requirements.md §7.1 E-1. Not implemented yet.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "producer: not implemented yet")
	os.Exit(1)
}
