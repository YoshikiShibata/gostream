#!/bin/bash
#
# Runs the full local verification: formatting check, go vet, and
# race-enabled tests across a range of GOMAXPROCS values.

set -euo pipefail

cd "$(dirname "$0")"

unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "The following files are not gofmt-formatted:"
	echo "$unformatted"
	exit 1
fi

go vet ./...

for maxprocs in 1 4 8 16 32 64 128 256; do
	echo "GOMAXPROCS=$maxprocs"
	GOMAXPROCS=$maxprocs go test -race -count=1 ./...
	echo ""
done
