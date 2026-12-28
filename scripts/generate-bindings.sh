#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

OUT_DIR="${OUT_DIR:-$ROOT_DIR/generated}"
TARGET_DIR="${CARGO_TARGET_DIR:-$ROOT_DIR/target}"
GO_MOD_DIR="$ROOT_DIR/go"

echo "==> Compilando rhea-uniffi e tethys-uniffi em modo release..."
cargo build --release -p rhea-uniffi -p tethys-uniffi

LIB_DIR="$TARGET_DIR/release"
if [[ -n "${CARGO_BUILD_TARGET:-}" ]]; then
    LIB_DIR="$TARGET_DIR/${CARGO_BUILD_TARGET}/release"
fi

RHEA_LIB="$LIB_DIR/librhea_uniffi.so"
TETHYS_LIB="$LIB_DIR/libtethys_uniffi.so"

for lib in "$RHEA_LIB" "$TETHYS_LIB"; do
    if [[ ! -f "$lib" ]]; then
        echo "Erro: biblioteca não encontrada em $lib" >&2
        exit 1
    fi
done

echo "==> Compilando uniffi-bindgen e uniffi-bindgen-go..."
env -u CARGO_BUILD_TARGET cargo build --release -p uniffi-bindgen -p sdk-uniffi-bindgen-go
BINDGEN_BIN="$TARGET_DIR/release/uniffi-bindgen"
BINDGEN_GO_BIN="$TARGET_DIR/release/uniffi-bindgen-go"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/lib" "$OUT_DIR/python" "$OUT_DIR/kotlin" "$OUT_DIR/swift"
cp "$RHEA_LIB" "$TETHYS_LIB" "$OUT_DIR/lib/"

for lang in python kotlin swift; do
    echo "==> Gerando bindings para $lang..."
    "$BINDGEN_BIN" generate --library "$RHEA_LIB" --language "$lang" --out-dir "$OUT_DIR/$lang"
    "$BINDGEN_BIN" generate --library "$TETHYS_LIB" --language "$lang" --out-dir "$OUT_DIR/$lang"
done

# Copia os .so para o diretório Python para importação imediata em testes locais.
cp "$RHEA_LIB" "$TETHYS_LIB" "$OUT_DIR/python/"

echo "==> Gerando bindings Go em $GO_MOD_DIR/internal..."
mkdir -p "$GO_MOD_DIR/internal/rhea_uniffi" "$GO_MOD_DIR/internal/tethys_uniffi"
"$BINDGEN_GO_BIN" --library --out-dir "$GO_MOD_DIR/internal" "$RHEA_LIB"
"$BINDGEN_GO_BIN" --library --out-dir "$GO_MOD_DIR/internal" "$TETHYS_LIB"

# Determina subdiretório de arquitetura Go para empacotamento em generated/go.
GO_ARCH_DIR=""
case "${CARGO_BUILD_TARGET:-$(uname -m)}" in
    x86_64*|amd64)
        GO_ARCH_DIR="linux_amd64"
        ;;
    aarch64*|arm64)
        GO_ARCH_DIR="linux_arm64"
        ;;
esac

if [[ -f "$GO_MOD_DIR/go.mod" ]]; then
    mkdir -p "$OUT_DIR/go/lib"
    cp "$GO_MOD_DIR/go.mod" "$OUT_DIR/go/"
    if [[ -f "$GO_MOD_DIR/go.sum" ]]; then
        cp "$GO_MOD_DIR/go.sum" "$OUT_DIR/go/"
    fi
    cp -r "$GO_MOD_DIR/internal" "$OUT_DIR/go/"
    if [[ -d "$GO_MOD_DIR/rhea" ]]; then
        cp -r "$GO_MOD_DIR/rhea" "$OUT_DIR/go/"
    fi
    if [[ -d "$GO_MOD_DIR/tethys" ]]; then
        cp -r "$GO_MOD_DIR/tethys" "$OUT_DIR/go/"
    fi
    if [[ -n "$GO_ARCH_DIR" ]]; then
        mkdir -p "$OUT_DIR/go/lib/$GO_ARCH_DIR"
        cp "$RHEA_LIB" "$TETHYS_LIB" "$OUT_DIR/go/lib/$GO_ARCH_DIR/"
    else
        cp "$RHEA_LIB" "$TETHYS_LIB" "$OUT_DIR/go/lib/"
    fi
fi

echo "==> Bindings gerados com sucesso em $OUT_DIR e $GO_MOD_DIR/internal"
