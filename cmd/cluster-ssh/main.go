// cluster-ssh prepares key-based SSH access to cluster nodes for one-click deployment.
package main

import (
	"io"
	"os"
	"time"

	"iot-platform/internal/clusterssh"
)

type config struct {
	keyPath, knownHosts, user, comment string
	port                               int
	timeout                            time.Duration
}

func (c config) toExported() clusterssh.Config {
	return clusterssh.Config{
		KeyPath:    c.keyPath,
		KnownHosts: c.knownHosts,
		User:       c.user,
		Comment:    c.comment,
		Port:       c.port,
		Timeout:    c.timeout,
	}
}

func main() {
	os.Exit(clusterssh.RunCLI(os.Args[1:]))
}

func readPasswords(r io.Reader) (map[string]string, error) {
	return clusterssh.ReadPasswords(r)
}

func check(c config, hosts []string) map[string]error {
	return clusterssh.Check(c.toExported(), hosts)
}

func bootstrap(c config, hosts []string, passwords map[string]string) (map[string]error, error) {
	return clusterssh.Bootstrap(c.toExported(), hosts, passwords)
}
