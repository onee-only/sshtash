#!/usr/bin/env bash
# Installs pinned development tools into this directory (tools/).
set -euo pipefail

# Directory this script lives in (tools/).
TOOLS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Pinned tool versions.
GOLANGCI_LINT_VERSION="v2.15.0"
GOCREDITS_VERSION="v1.1.0"
GO_LICENSES_VERSION="v2.0.1"

# The tools are built with the Go the module asks for (go.mod), not
# whichever is installed: go-licenses tells the standard library by the
# GOROOT it was built with, and finds none of it under another.
GO_TOOLCHAIN="$(cd "${TOOLS_DIR}/.." && go env GOVERSION)"

install_tool() {
	local name="$1" pkg="$2" version="$3"
	echo "installing ${name}@${version} (${GO_TOOLCHAIN}) -> ${TOOLS_DIR}"
	GOTOOLCHAIN="${GO_TOOLCHAIN}" GOBIN="${TOOLS_DIR}" go install "${pkg}@${version}"
}

install_tool golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint "${GOLANGCI_LINT_VERSION}"
install_tool gocredits github.com/Songmu/gocredits/cmd/gocredits "${GOCREDITS_VERSION}"
install_tool go-licenses github.com/google/go-licenses/v2 "${GO_LICENSES_VERSION}"
