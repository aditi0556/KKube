// Command image-manager is the KairoKube Image Manager: builds checkpoint OCI images and pushes/pulls them via the registry.
//
// See requirements.md §4.1 C2, FR-2. Not implemented yet.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "image-manager: not implemented yet")
	os.Exit(1)
}
