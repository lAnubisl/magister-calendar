#!/bin/sh
set -eu

# The deployment host is a 32-bit ARMv6 machine, independent of CI architecture.
export CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6
mkdir -p dist
go build -trimpath -buildvcs=false -o dist/magister-calendar ./cmd/magister-calendar
(
    cd dist
    sha256sum magister-calendar > magister-calendar.sha256
    sha256sum -c magister-calendar.sha256
)
