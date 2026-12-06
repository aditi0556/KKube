// Command consumer is the KairoKube Consumer: StatefulSet workload that consumes messages with a configurable processing delay.
//
// See requirements.md §7.1 E-2, E-3. Not implemented yet.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "consumer: not implemented yet")
	os.Exit(1)
}
