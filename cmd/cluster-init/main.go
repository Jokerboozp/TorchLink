// cluster-init prepares shared middleware once per deployment.
package main

import (
	"os"

	"iot-platform/internal/clusterinit"
)

type topicState = clusterinit.TopicState

var (
	planTopics       = clusterinit.PlanTopics
	clickhouseTables = clusterinit.ClickHouseTables
)

func main() {
	os.Exit(clusterinit.RunCLI(os.Args[1:]))
}
