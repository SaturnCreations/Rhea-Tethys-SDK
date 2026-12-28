#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

OUT_DIR="${OUT_DIR:-$ROOT_DIR/generated}"
TARGET_DIR="${CARGO_TARGET_DIR:-$ROOT_DIR/target}"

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

echo "==> Compilando uniffi-bindgen..."
cargo build --release -p uniffi-bindgen
BINDGEN_BIN="$TARGET_DIR/release/uniffi-bindgen"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/python" "$OUT_DIR/kotlin" "$OUT_DIR/swift"

for lang in python kotlin swift; do
    echo "==> Gerando bindings para $lang..."
    "$BINDGEN_BIN" generate --library "$RHEA_LIB" --language "$lang" --out-dir "$OUT_DIR/$lang"
    "$BINDGEN_BIN" generate --library "$TETHYS_LIB" --language "$lang" --out-dir "$OUT_DIR/$lang"
done

# Copia os .so para o diretório Python para importação imediata em testes locais.
cp "$RHEA_LIB" "$TETHYS_LIB" "$OUT_DIR/python/"

echo "==> Bindings gerados com sucesso em $OUT_DIR"
