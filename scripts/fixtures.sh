#!/usr/bin/env bash
# Generate a state fixture by applying testdata/live with a real terraform or
# tofu binary using a local state file.
#
#   scripts/fixtures.sh <terraform|tofu> [binary] [outdir]
#
# The family name selects the output directory (testdata/terraform or
# testdata/tofu). binary defaults to the family name and is looked up on PATH;
# pass an explicit path to generate fixtures for other versions. The fixture is
# written to <outdir>/<version>.tfstate, and the golden output must then be
# regenerated with `go test ./tfstate -run TestGolden -update`.
#
# Requires network access for `init` to download the null, random and local
# providers. Apply itself is local only.
set -euo pipefail

family="${1:?usage: fixtures.sh <terraform|tofu> [binary] [outdir]}"
bin="${2:-$family}"
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
outdir="${3:-$repo_root/testdata/$family}"

case "$family" in
  terraform|tofu) ;;
  *) echo "family must be terraform or tofu, got $family" >&2; exit 2 ;;
esac

if ! command -v "$bin" >/dev/null 2>&1 && [ ! -x "$bin" ]; then
  echo "binary not found: $bin" >&2
  exit 2
fi

version="$("$bin" version | head -n1 | sed -E 's/^(Terraform|OpenTofu) v//')"
if [ -z "$version" ]; then
  echo "could not determine version from: $bin version" >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp -R "$repo_root/testdata/live/." "$work/"

# Keep provider downloads out of the working tree and make runs repeatable.
export TF_IN_AUTOMATION=1
export TF_INPUT=0
export TF_CLI_ARGS_init="-no-color"
export TF_CLI_ARGS_apply="-no-color -auto-approve"
export TF_PLUGIN_CACHE_DIR="${TF_PLUGIN_CACHE_DIR:-$HOME/.terraform.d/plugin-cache}"
mkdir -p "$TF_PLUGIN_CACHE_DIR"

(
  cd "$work"
  "$bin" init >/dev/null
  "$bin" apply >/dev/null
  "$bin" taint -no-color null_resource.tainted >/dev/null
)

mkdir -p "$outdir"
dest="$outdir/$version.tfstate"
cp "$work/terraform.tfstate" "$dest"
echo "wrote $dest"
