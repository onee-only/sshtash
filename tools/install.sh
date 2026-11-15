#!/usr/bin/env bash
# Installs pinned development tools into this directory (tools/).
set -euo pipefail

# Directory this script lives in (tools/).
TOOLS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Pinned tool versions.
GOLANGCI_LINT_VERSION="v2.15.0"

install_tool() {
	local name="$1" pkg="$2" version="$3"
	echo "installing ${name}@${version} -> ${TOOLS_DIR}"
	GOBIN="${TOOLS_DIR}" go install "${pkg}@${version}"
}

install_tool golangci-lint github.com/golangci/golangci-lint/v2/cmd/golangci-lint "${GOLANGCI_LINT_VERSION}"
