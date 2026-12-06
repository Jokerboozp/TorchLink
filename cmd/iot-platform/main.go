package main

import (
	"os"
	"path/filepath"
	"strings"

	"iot-platform/internal/adapters/clickhouse/migratecli"
	"iot-platform/internal/capacity"
	"iot-platform/internal/clusterinit"
	"iot-platform/internal/clusterplan"
	"iot-platform/internal/clusterssh"
	"iot-platform/internal/platformapp"
)

func main() {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "iot-access-gateway":
		platformapp.Run("gateway")
	case "capacity-test":
		os.Exit(capacity.RunCLI(os.Args[1:]))
	case "cluster-render":
		os.Exit(clusterplan.RunRenderCLI(os.Args[1:]))
	case "cluster-init":
		os.Exit(clusterinit.RunCLI(os.Args[1:]))
	case "cluster-ssh":
		os.Exit(clusterssh.RunCLI(os.Args[1:]))
	case "clickhouse-migrate":
		os.Exit(migratecli.RunCLI(os.Args[1:]))
	default:
		platformapp.Run("")
	}
}
