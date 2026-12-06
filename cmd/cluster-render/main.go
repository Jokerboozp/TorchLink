// cluster-render validates a cluster inventory and writes one Compose project
// per node plus shared configuration. It never contacts the nodes; deploy
// with scripts/cluster-deploy.sh (or .ps1).
package main

import (
	"io"
	"os"

	"iot-platform/internal/clusterplan"
)

func main() {
	os.Exit(clusterplan.RunRenderCLI(os.Args[1:]))
}

func generateInventory(path, name, nodes string, video, capacity bool) error {
	return clusterplan.GenerateInventoryFile(path, name, nodes, video, capacity)
}

func readSecretInputs(r io.Reader) (clusterplan.SecretInputs, error) {
	return clusterplan.ReadSecretInputs(r)
}

func run(inventory, secretsPath, out string, check bool) error {
	return clusterplan.RunRender(inventory, secretsPath, out, check)
}
