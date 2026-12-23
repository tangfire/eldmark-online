#!/usr/bin/env bash
# M7-03 §A: reproducible Terrain3D 1.0.2 native dependency preparation.
#
# Native libraries are NOT committed (root .gitignore ignores **/bin/). This
# script imports the version-matched libraries from a local, legal Terrain3D
# 1.0.2 source directory (an extracted official release archive
# Terrain3D_v1.0.2-stable.zip or a Terrain3D 1.0.2 checkout), verifies the
# plugin version and SHA256 checksums from terrain3d_bins.sha256, and copies
# only the host platform's libraries into godot-client/addons/terrain_3d/bin/.
#
# Usage:
#   bash scripts/prepare_terrain3d.sh --source=/path/to/Terrain3D-1.0.2 [--platform=auto|windows|linux|macos]
#   bash scripts/prepare_terrain3d.sh --check [--platform=...]
# Exit: 0 OK; 1 missing/invalid/mismatch; 2 usage.
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ADDON_REL="godot-client/addons/terrain_3d"
MANIFEST="$ROOT/$ADDON_REL/terrain3d_bins.sha256"
SOURCE=""
PLATFORM="auto"
MODE="install"

usage() {
  sed -n '2,16p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}
for arg in "$@"; do
  case "$arg" in
    --check) MODE="check" ;;
    --source=*) SOURCE="${arg#--source=}" ;;
    --platform=*) PLATFORM="${arg#--platform=}" ;;
    --root=*) ROOT="${arg#--root=}" ;;
    --help|-h) usage; exit 0 ;;
    --source|--platform|--root)
      echo "ERROR: $arg needs a value (use $arg=...)" >&2; exit 2 ;;
    *) echo "ERROR: unknown argument: $arg" >&2; usage >&2; exit 2 ;;
  esac
done
# support "--source DIR" / "--platform X" / "--root DIR" too
prev=""
for arg in "$@"; do
  if [ "$prev" = "--source" ]; then SOURCE="$arg"; fi
  if [ "$prev" = "--platform" ]; then PLATFORM="$arg"; fi
  if [ "$prev" = "--root" ]; then ROOT="$arg"; fi
  prev="$arg"
done
MANIFEST="$ROOT/$ADDON_REL/terrain3d_bins.sha256"
ADDON_DIR="$ROOT/$ADDON_REL"
BIN_DIR="$ADDON_DIR/bin"

die() { echo "ERROR: $*" >&2; exit 1; }
[ -f "$MANIFEST" ] || die "manifest missing: $MANIFEST"
EXPECTED_VERSION="$(grep -E '^# terrain3d-version=' "$MANIFEST" | head -1 | cut -d= -f2-)"
[ -n "$EXPECTED_VERSION" ] || die "manifest has no terrain3d-version: $MANIFEST"
PLUGIN_CFG="$ADDON_DIR/plugin.cfg"
DESCRIPTOR="$ADDON_DIR/terrain.gdextension"
[ -f "$PLUGIN_CFG" ] || die "addon plugin.cfg missing: $PLUGIN_CFG"
[ -f "$DESCRIPTOR" ] || die "addon descriptor missing: $DESCRIPTOR"
INSTALLED_VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$PLUGIN_CFG" | head -1)"
[ "$INSTALLED_VERSION" = "$EXPECTED_VERSION" ] || die "installed Terrain3D version '$INSTALLED_VERSION' != expected '$EXPECTED_VERSION' (plugin.cfg)"

case "$PLATFORM" in
  auto)
    case "$(uname -s)" in
      MINGW*|MSYS*|CYGWIN*) PLATFORM="windows" ;;
      Linux*) PLATFORM="linux" ;;
      Darwin*) PLATFORM="macos" ;;
      *) die "unsupported host $(uname -s); pass --platform=windows|linux|macos" ;;
    esac ;;
  windows|linux|macos) ;;
  *) die "unknown platform '$PLATFORM' (auto|windows|linux|macos)" ;;
esac

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    die "no sha256sum/shasum available"
  fi
}

REQUIRED="$(awk -v p="$PLATFORM" '!/^#/ && NF>=3 && $1==p {print $2" "$3}' "$MANIFEST")"
[ -n "$REQUIRED" ] || die "manifest has no entries for platform '$PLATFORM'"

check_descriptor() {
  local rel="$1"
  grep -Fq "res://addons/terrain_3d/bin/$rel" "$DESCRIPTOR" \
    || die "descriptor terrain.gdextension does not declare res://addons/terrain_3d/bin/$rel"
}

check_installed() {
  local bad=0 count=0
  while read -r want rel; do
    [ -n "$rel" ] || continue
    count=$((count+1))
    check_descriptor "$rel" || bad=1
    local path="$BIN_DIR/$rel"
    if [ ! -f "$path" ]; then
      echo "MISSING Terrain3D native library ($PLATFORM): addons/terrain_3d/bin/$rel (expected sha256 $want)" >&2
      bad=1
      continue
    fi
    local got
    got="$(sha256_file "$path")"
    if [ "$got" != "$want" ]; then
      echo "INVALID Terrain3D native library ($PLATFORM): addons/terrain_3d/bin/$rel" >&2
      echo "  expected sha256 $want" >&2
      echo "  actual   sha256 $got (wrong Terrain3D version or corrupted file)" >&2
      bad=1
    fi
  done <<< "$REQUIRED"
  return "$bad"
}

if [ "$MODE" = "check" ]; then
  if check_installed; then
    echo "TERRAIN3D_CHECK_OK version=$EXPECTED_VERSION platform=$PLATFORM files=$(printf '%s\n' "$REQUIRED" | wc -l | tr -d ' ')"
    exit 0
  fi
  echo "HINT: obtain the official Terrain3D $EXPECTED_VERSION release ($(grep -E '^# archive-url=' "$MANIFEST" | head -1 | cut -d= -f2-)), then run:" >&2
  echo "      bash scripts/prepare_terrain3d.sh --source=<extracted Terrain3D $EXPECTED_VERSION dir>" >&2
  echo "      The offline Go demo does not need Terrain3D; Godot/world/Terrain3D tests are BLOCKED until prepared." >&2
  exit 1
fi

[ -n "$SOURCE" ] || die "install needs --source=<Terrain3D $EXPECTED_VERSION dir> (or use --check)"
[ -d "$SOURCE" ] || die "source directory not found: $SOURCE"

# If the source carries plugin.cfg, its version must match exactly (a wrong
# version must never pass even if some files happened to exist).
SRC_PLUGIN=""
for cand in "$SOURCE/addons/terrain_3d/plugin.cfg" "$SOURCE/plugin.cfg"; do
  if [ -f "$cand" ]; then SRC_PLUGIN="$cand"; break; fi
done
if [ -n "$SRC_PLUGIN" ]; then
  SRC_VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$SRC_PLUGIN" | head -1)"
  [ "$SRC_VERSION" = "$EXPECTED_VERSION" ] || die "source Terrain3D version '$SRC_VERSION' != expected '$EXPECTED_VERSION' ($SRC_PLUGIN)"
else
  echo "NOTE: source has no plugin.cfg; validating exact Terrain3D $EXPECTED_VERSION binaries by SHA256"
fi

SRC_BIN=""
for cand in "$SOURCE/addons/terrain_3d/bin" "$SOURCE/bin" "$SOURCE/addons/terrain_3d" "$SOURCE"; do
  if [ -d "$cand" ] && ls "$cand"/libterrain.* >/dev/null 2>&1; then SRC_BIN="$cand"; break; fi
done
[ -n "$SRC_BIN" ] || die "source '$SOURCE' has no Terrain3D native libraries (looked for libterrain.* in $SOURCE/addons/terrain_3d/bin, $SOURCE/bin, $SOURCE/addons/terrain_3d, $SOURCE)"

# Validate every required file before copying anything (no partial install).
while read -r want rel; do
  [ -n "$rel" ] || continue
  check_descriptor "$rel"
  src="$SRC_BIN/$rel"
  [ -f "$src" ] || die "source is missing required file for $PLATFORM: $rel (looked in $SRC_BIN)"
  got="$(sha256_file "$src")"
  [ "$got" = "$want" ] || die "checksum mismatch for $rel ($src): expected $want, got $got (not Terrain3D $EXPECTED_VERSION)"
done <<< "$REQUIRED"

# Copy and re-verify at destination.
mkdir -p "$BIN_DIR" || die "cannot create $BIN_DIR"
while read -r want rel; do
  [ -n "$rel" ] || continue
  src="$SRC_BIN/$rel"
  dst="$BIN_DIR/$rel"
  mkdir -p "$(dirname "$dst")" || die "cannot create $(dirname "$dst")"
  cp -f "$src" "$dst" || die "copy failed: $src -> $dst"
  got="$(sha256_file "$dst")"
  [ "$got" = "$want" ] || die "post-copy checksum mismatch for $dst: expected $want, got $got"
  echo "OK   $rel sha256=$want"
done <<< "$REQUIRED"

echo "TERRAIN3D_PREPARED version=$EXPECTED_VERSION platform=$PLATFORM files=$(printf '%s\n' "$REQUIRED" | wc -l | tr -d ' ') source=$SRC_BIN"
