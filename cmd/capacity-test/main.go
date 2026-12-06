// Command capacity-test runs the one-click capacity measurement in
// internal/capacity: plan validation, multi-agent load, verification, search
// and reports. See docs/DEVELOPMENT.md#容量验证.
package main

import (
	"os"

	"iot-platform/internal/capacity"
)

func main() {
	os.Exit(capacity.RunCLI(os.Args[1:]))
}
