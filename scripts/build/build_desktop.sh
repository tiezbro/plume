#!/usr/bin/env bash
# build_desktop.sh 统一组装本地桌面包的 CLI、rg 与 JS/TS 服务，再执行 macOS 最终瘦身签名。
set -euo pipefail
export GOWORK=off
if [ -z "${CI:-}" ]; then
  export GOMAXPROCS="${GOMAXPROCS:-4}"
fi
BUILD_P="${PLUME_TEST_P:-3}"
TARGET_OS="$(go env GOOS)"
TARGET_ARCH="$(go env GOARCH)"
TARGET="${TARGET_OS}/${TARGET_ARCH}"
OUT_ROOT="${1:-build}"
OUT="${OUT_ROOT}/${TARGET_OS}-${TARGET_ARCH}"
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/plume-bundle-tools.XXXXXX")"
RES="resources/${TARGET_OS}-${TARGET_ARCH}"
if [ -e "$RES" ]; then
  echo "FAIL: 平台资源目录已存在，请先核对并移出该目录: $RES" >&2
  rm -rf "$STAGE"
  exit 1
fi
cleanup() { rm -rf "$STAGE" "$RES"; }
trap cleanup EXIT
CLI="$STAGE/plume-plugin"
if [ "$TARGET_OS" = windows ]; then CLI="$CLI.exe"; fi
CGO_ENABLED=0 go build -p "$BUILD_P" -ldflags="-s -w" -o "$CLI" ./internal/plugin/cli/plume-plugin
python3 scripts/build/bundle_tools.py stage --platform "$TARGET" --out "$STAGE/tools-stage" --cli "$CLI"
if [ "$TARGET_OS" != darwin ]; then
  mkdir -p "$RES"
  cp -R "$STAGE/tools-stage/." "$RES/"
fi
if [ -z "${MYGO_LDFLAGS:-}" ]; then
  OTA_META="$(python3 - "$TARGET_OS" "$TARGET_ARCH" <<'PY'
import json, sys
goos, goarch = sys.argv[1], sys.argv[2]
with open("mygo.json", "r", encoding="utf-8") as f:
    cfg = json.load(f)
upd = cfg.get("updates") or {}
pub = str(upd.get("publicKey") or "").strip()
repo = str(upd.get("github") or "").strip()
if pub and repo and pub != "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=":
    feed = f"https://github.com/{repo}/releases/latest/download/update-{goos}-{goarch}.json"
    print(f"{pub}\t{feed}")
PY
)"
  if [ -n "$OTA_META" ]; then
    OTA_PUBKEY="${OTA_META%%$'\t'*}"
    OTA_FEED_URL="${OTA_META#*$'\t'}"
    export MYGO_LDFLAGS="-X 'plume/internal/infra/platform/ota.embeddedPublicKey=${OTA_PUBKEY}' -X 'plume/internal/infra/platform/ota.embeddedFeedURL=${OTA_FEED_URL}' -X 'plume/internal/infra/platform/ota.embeddedChannel=stable'"
  fi
fi
GOFLAGS="" python3 scripts/build/mygo_locale.py go tool mygo build -o "$OUT_ROOT" -skip-dmg
if [ "$TARGET_OS" = darwin ]; then
  BIN_DIR="$OUT/Plume.app/Contents/MacOS"
  cp "$STAGE/tools-stage/plume-plugin" "$STAGE/tools-stage/rg" "$BIN_DIR/"
  mkdir -p "$OUT/Plume.app/Contents/Resources/tools"
  cp -R "$STAGE/tools-stage/tools/." "$OUT/Plume.app/Contents/Resources/tools/"
  bash scripts/build/slim_macos_app.sh "$OUT/Plume.app"
  python3 scripts/build/bundle_tools.py verify --platform "$TARGET" --out "$BIN_DIR"
else
  APP_BIN="$(find "$OUT" -maxdepth 3 -type f \( -name Plume -o -name Plume.exe -o -name plume \) | head -n 1)"
  test -n "$APP_BIN"
  python3 scripts/build/bundle_tools.py verify --platform "$TARGET" --out "$(dirname "$APP_BIN")"
fi
