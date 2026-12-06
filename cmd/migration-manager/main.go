// Command migration-manager is the KairoKube Migration Manager: drives the S3 migration phases through the Kubernetes API Server.
//
// See requirements.md §4.1 C1, §5. Not implemented yet.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "migration-manager: not implemented yet")
	os.Exit(1)
}
