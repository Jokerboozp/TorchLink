package main

import (
	"os"
	"path/filepath"
	"strings"

	"iot-platform/internal/platformapp"
)

func main() {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "iot-access-gateway":
		platformapp.Run("gateway")
	default:
		platformapp.Run("")
	}
}
