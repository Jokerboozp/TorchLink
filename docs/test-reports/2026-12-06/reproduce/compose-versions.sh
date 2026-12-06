#!/usr/bin/env bash
set -eu
source "$1"
fail=0
for version in 2.24.4 2.40.3 2.40.3+ds1 2.40.3+ds1-0ubuntu1~24.04.1; do
  docker() { printf '%s\n' "$version"; }
  if docker_compose_ready; then echo "PASS $version"; else echo "FAIL supported version rejected: $version"; fail=1; fi
done
for version in 2.24.3 2.10.0; do
  if docker_compose_ready; then echo "FAIL old version accepted: $version"; fail=1; else echo "PASS rejects $version"; fi
done
exit "$fail"
