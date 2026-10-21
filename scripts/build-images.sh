#!/usr/bin/env bash
# Build the local images an args file needs: one per execution client it names
# (pbt-geth, besu-pbt, erigon-pbt) plus the genesis generator and our tools.
# Local tags only -- do not run kurtosis with --image-download always.
# Usage: scripts/build-images.sh [args-file]   (IMAGES=geth,egg,tools overrides the list)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ARGS="${1:-$ROOT/args/tree-at-genesis.yaml}"
PLATFORM="${PBT_PLATFORM:-linux/arm64}"

# Where the forks live: the pinned checkouts scripts/sources.sh keeps, or yours.
SRC="${PBT_SRC_DIR:-$ROOT/../pbt-devnet-src}"
GETH_SRC="${PBT_GETH_SRC:-$SRC/geth}"
ERIGON_SRC="${PBT_ERIGON_SRC:-$SRC/erigon}"
EGG_SRC="${PBT_EGG_SRC:-$SRC/egg}"
NETHERMIND_SRC="${PBT_NETHERMIND_SRC:-$SRC/nethermind}"
# The offline lap needs every producer and consumer on the same artifact format.
OFFLINE=""
grep -qE '^\s*offline:' "$ARGS" && OFFLINE=1

echo "==> platform:  $PLATFORM"
echo "==> args file: $ARGS"

# Prints what a checkout actually is (commit + branch), not just that it built.
provenance() {
  local dir=$1
  local at on
  at="$(git -C "$dir" rev-parse --short HEAD 2>/dev/null || echo 'not a git checkout')"
  on="$(git -C "$dir" branch --show-current 2>/dev/null || true)"
  [[ -n "$on" ]] && at="$at on $on"
  echo "$at"
}

# Refuses a source tree that cannot express the fork; a client built without it silently
# starts on the merkle-patricia trie with binaryTrieTime ignored.
require_capability() {
  local name=$1 dir=$2 needle=$3 file=$4 fix=$5
  [[ -d "$dir" ]] || return 0          # build_from reports a missing checkout
  if [[ -f "$dir/$file" ]] && grep -q "$needle" "$dir/$file"; then
    return 0
  fi
  echo "!! $name: $dir cannot express the binary tree." >&2
  echo "   $file has no $needle, so the build would produce a client that" >&2
  echo "   ignores \"binaryTrieTime\" in genesis and runs on the merkle-patricia trie." >&2
  echo "   source is at $(provenance "$dir")" >&2
  echo "   $fix" >&2
  exit 1
}

# build_from name image dir note [dockerfile]: dockerfile defaults to the checkout's own.
build_from() {
  local name=$1 image=$2 dir=$3 note=$4 dockerfile=${5:-}
  if [[ ! -d "$dir" ]]; then
    echo "!! $name: no checkout at $dir" >&2
    echo "   $note" >&2
    exit 1
  fi
  echo "==> $name -> $image"
  echo "    source: $dir ($(provenance "$dir"))"
  # .dockerignore keeps build artifacts and nested worktrees out of the build context.
  [[ -f "$dir/.dockerignore" ]] || echo "    WARNING: no .dockerignore in $dir — context may be huge" >&2
  docker build --platform "$PLATFORM" ${dockerfile:+-f "$dockerfile"} -t "$image" "$dir"
  echo
}

# The offline-migration hook goes on as one thin layer over the client image.
wrap() {
  echo "==> $2 (offline-migration hook over $1)"
  docker build --platform "$PLATFORM" --build-arg "BASE=$1" -t "$2" "$ROOT/images/$3"
  echo
}

# IMAGES defaults to what the args file names: a client image is built only when a
# participant runs it, so the migration profiles never build besu or erigon.
needed() {
  local list="egg,tools"
  grep -q 'el_image: *pbt-geth:local'   "$ARGS" && list="geth,$list"
  grep -q 'el_image: *besu-pbt:local'   "$ARGS" && list="besu,$list"
  grep -q 'el_image: *erigon-pbt:local' "$ARGS" && list="erigon,$list"
  grep -q 'el_image: *nethermind-pbt:local' "$ARGS" && list="nethermind,$list"
  echo "$list"
}
IMAGES="${IMAGES:-$(needed)}"
echo "==> images:    $IMAGES"
echo
want() {
  case ",$IMAGES," in
  *",$1,"*) return 0 ;;
  *) return 1 ;;
  esac
}

if want geth; then
require_capability "geth (EIP-8297)" "$GETH_SRC" 'json:"binaryTrieTime' "params/config.go" \
  "fix: git -C $GETH_SRC checkout pbt"
# Both needles below have failure shapes that look like success if built from the wrong branch.
require_capability "geth (EIP-8347 tooling)" "$GETH_SRC" 'bintrieImportCommand' "cmd/geth/bintrie_import.go" \
  "fix: git -C $GETH_SRC checkout pbt"
# Load-bearing symbols on the current pbt tip: the shadow-tree follower and the window knob.
require_capability "geth (EIP-8347 follower)" "$GETH_SRC" 'newBintrieFollower' "core/bintrie_follower.go" \
  "fix: git -C $GETH_SRC checkout pbt (needs the online state-migration merge)"
require_capability "geth (migration window)" "$GETH_SRC" 'MigrationWindowBlocks' "core/blockchain.go" \
  "fix: git -C $GETH_SRC checkout pbt (needs the online state-migration merge)"
if [[ -n "$OFFLINE" ]]; then
require_capability "geth (EIP-8347 tagged snapshot)" "$GETH_SRC" 'tagStorageSingle' "cmd/geth/bintrie_artifacts.go" \
  "fix: point PBT_GETH_SRC at a pbt checkout at or past fbfd486b (CPerezz/go-ethereum#47)"
# The swap restarts geth with the import flags: it imports while it keeps following.
require_capability "geth (EIP-8347 online import)" "$GETH_SRC" 'pbt.import.snapshot' "cmd/utils/flags.go" \
  "fix: keep the default geth pin, or point PBT_GETH_REF at a commit with --pbt.import.* (CPerezz/go-ethereum#61)"
fi
build_from "geth (EIP-8297)" "pbt-geth:base" "$GETH_SRC" \
  "run scripts/sources.sh, or set PBT_GETH_SRC"
wrap pbt-geth:base pbt-geth:local geth
fi

if want besu; then
# Two Gradle stages then a docker build, all in build-besu.sh; it needs a JDK 25 on the host.
PBT_BESU_IMAGE=besu-pbt:base "$ROOT/scripts/build-besu.sh"
wrap besu-pbt:base besu-pbt:local besu
fi

if want erigon; then
# Needle is the genesis path: parsing binaryTrieTime alone isn't enough without COMMITMENT_BIN.
require_capability "erigon (EIP-8297)" "$ERIGON_SRC" 'ResolveErigonDBSettingsForGenesis' \
  "execution/state/genesiswrite/genesis_write.go" "fix: git -C $ERIGON_SRC checkout binary-trie && git -C $ERIGON_SRC pull"
if [[ -n "$OFFLINE" ]]; then
require_capability "erigon (EIP-8347 export)" "$ERIGON_SRC" '"export-pbt"' "cmd/utils/app/export_pbt_cmd.go" \
  "fix: point PBT_ERIGON_SRC at a binary-trie checkout at or past 0467984f"
fi
build_from "erigon (EIP-8297)" "erigon-pbt:local" "$ERIGON_SRC" \
  "run scripts/sources.sh, or set PBT_ERIGON_SRC"
fi

if want nethermind; then
# NuGet's audit turns advisories published after the pin into NU1903 errors (the
# repo builds warnings as errors): a pinned commit must build the same way every
# day, so the audit is off for this image. Upstream's Dockerfile is used as is
# otherwise.
nm_dockerfile=""
if [[ -f "$NETHERMIND_SRC/Dockerfile" ]]; then
  nm_dockerfile="$(mktemp)"
  trap 'rm -f "$nm_dockerfile"' EXIT
  sed 's|dotnet restore --locked-mode|dotnet restore --locked-mode -p:NuGetAudit=false|' \
    "$NETHERMIND_SRC/Dockerfile" > "$nm_dockerfile"
  grep -q 'NuGetAudit=false' "$nm_dockerfile" || {
    echo "!! nethermind: $NETHERMIND_SRC/Dockerfile has no 'dotnet restore --locked-mode' line to patch" >&2
    echo "   source is at $(provenance "$NETHERMIND_SRC")" >&2
    exit 1
  }
fi
build_from "nethermind (EIP-8297)" "nethermind-pbt:base" "$NETHERMIND_SRC" \
  "run scripts/sources.sh, or set PBT_NETHERMIND_SRC" "$nm_dockerfile"
wrap nethermind-pbt:base nethermind-pbt:local nethermind
echo
fi

if want egg; then
require_capability "genesis generator" "$EGG_SRC" '"binaryTrieTime":' "apps/el-gen/generate_genesis.sh" \
  "fix: git -C $EGG_SRC checkout pbt"
build_from "genesis generator" "pbt-egg:local" "$EGG_SRC" \
  "run scripts/sources.sh, or set PBT_EGG_SRC"
fi

# Our three services come out of one Dockerfile and one module; only the command differs.
build_cmd() {
  echo "==> $1"
  docker build --platform "$PLATFORM" --build-arg "CMD=$2" -t "$1" "$ROOT"
}
if want tools; then
  build_cmd pbt-monitor:local pbtmonitor
  build_cmd pbt-hammer:local  pbthammer
  build_cmd pbt-chaos:local   pbtchaos
  build_cmd pbt-migration-monitor:local migration-monitor
  build_cmd pbt-migration-chaos:local   migration-chaos
  build_cmd pbt-migration-gate:local    migration-gate
fi

echo "done."
