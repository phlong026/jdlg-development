#!/usr/bin/env bash
set -euo pipefail

# Exercise real template dependencies while keeping the test selection focused.
service_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$service_dir"
export GOWORK=off
export GOTOOLCHAIN=local
go test -mod=readonly -race -count=1 -v -run '^TestTemplate' ./model ./route
