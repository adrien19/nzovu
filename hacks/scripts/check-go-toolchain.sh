#!/usr/bin/env bash
# Keeps every build on one Go toolchain. go.mod is the source of truth: CI,
# govulncheck and release binaries read it through setup-go's go-version-file,
# and the container builder images must match it.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
go_version="$(awk '$1 == "toolchain" { sub(/^go/, "", $2); toolchain = $2 } $1 == "go" { go = $2 } END { print (toolchain != "" ? toolchain : go) }' "${root}/go.mod")"
status=0

for dockerfile in "${root}/images/Dockerfile" "${root}/images/Dockerfile.sqlite"; do
  image_version="$(sed -nE 's/^FROM golang:([0-9][0-9.]*)-.*/\1/p' "${dockerfile}")"
  if [[ "${image_version}" != "${go_version}" ]]; then
    echo "error: ${dockerfile#"${root}/"} builds with Go ${image_version:-<unset>}, but go.mod selects Go ${go_version}; update both together" >&2
    status=1
  fi
done

if pinned="$(grep -nE 'go-version:' "${root}"/.github/workflows/*.yml)"; then
  echo "error: workflows must use 'go-version-file: go.mod' instead of a pinned go-version:" >&2
  echo "${pinned}" >&2
  status=1
fi

if [[ "${status}" -eq 0 ]]; then
  echo "Go toolchain ${go_version} is consistent across go.mod, workflows and container builders"
fi
exit "${status}"
