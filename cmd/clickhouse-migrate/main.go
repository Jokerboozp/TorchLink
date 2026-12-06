// clickhouse-migrate copies single-node telemetry and raw payload tables into a ClickHouse cluster.
package main

import (
	"context"
	"net/http"
	"os"

	"iot-platform/internal/adapters/clickhouse/migratecli"
)

type client struct {
	base string
	http *http.Client
}

type step = migratecli.Step

func run(ctx context.Context, src, dst client, cluster string, execute bool, only map[string]bool) ([]step, error) {
	return migratecli.Run(ctx, migratecli.Client{Base: src.base, HTTP: src.http}, migratecli.Client{Base: dst.base, HTTP: dst.http}, cluster, execute, only)
}

func main() {
	os.Exit(migratecli.RunCLI(os.Args[1:]))
}
