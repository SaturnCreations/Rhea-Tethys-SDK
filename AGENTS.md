# AGENTS.md — Rhea-Tethys-SDK

Guia de arquitetura, convenções e invariantes do repositório **Rhea-Tethys-SDK**.

## Visão Geral

O **Rhea-Tethys-SDK** é o workspace Rust (`edition = "2024"`, `resolver = "3"`, MSRV `1.100`) que expõe os clientes oficiais **`rhea-client`** e **`tethys-client`** via **UniFFI** para **Go**, **Python**, **Kotlin** e **Swift**, 100% focado em **Linux (`x86_64` e `aarch64`)**.

Toda comunicação de rede passa diretamente pelos crates oficiais em Rust — protocolo binário próprio **RTBP v1** sobre **TCP + TLS 1.3 / mTLS**, dialeto **TSL v2** no **Tethys** e **RSL v2** com verificação **BLAKE3** no **Rhea** — sem HTTP/REST e sem reimplementação de protocolo em outras linguagens.

## Estrutura

```text
Rhea-Tethys-SDK/
├── Cargo.toml                  # Workspace Cargo com dependências rhea-client e tethys-client
├── crates/
│   ├── rhea-uniffi/            # Wrapper UniFFI (cdylib + rlib) sobre rhea-client (RSL v2 + streaming BLAKE3)
│   ├── tethys-uniffi/          # Wrapper UniFFI (cdylib + rlib) sobre tethys-client (TSL v2 + lotes atômicos)
│   ├── uniffi-bindgen/         # CLI gerador de bindings UniFFI (Python, Kotlin, Swift)
│   └── uniffi-bindgen-go/      # CLI gerador de bindings UniFFI para Go (sdk-uniffi-bindgen-go)
├── go/                         # Módulo Go idiomático (rhea/, tethys/, internal/ via cgo)
├── scripts/
│   └── generate-bindings.sh    # Build release das .so + geração de bindings (Go, Python, Kotlin, Swift)
└── .github/workflows/
    └── release.yml             # CI + Release Linux multi-arch sob demanda (workflow_dispatch)
```

## Invariantes

1. **Zero duplicação de protocolo:** nunca reimplemente framing `RTBP v1`, TLS 1.3, handshake Ed25519 ou parsers TSL/RSL aqui; tudo delega para `rhea-client` e `tethys-client`.
2. **Segurança de memória:** `#![forbid(unsafe_code)]` em `uniffi-bindgen` e nos módulos `runtime.rs`; `#![deny(unsafe_code)]` em `rhea-uniffi` e `tethys-uniffi`, restringindo `#[allow(unsafe_code)]` estritamente às macros geradas pelo `uniffi`.
3. **Runtime Tokio encapsulado:** cada crate gerencia seu próprio runtime multi-thread via `OnceLock`, oferecendo API segura para chamadas síncronas ou assíncronas via FFI.
4. **Streaming com memória constante no Rhea:** `upload_file` e `download_file` recebem apenas caminhos de arquivo e transmitem via `tokio::fs::File` com verificação **BLAKE3** ponta a ponta (zero payload na fronteira `cgo`), e `open_upload`/`open_download` (`UploadReader`/`DownloadWriter` em Go) fazem streaming incremental em chunks (`O(chunk_size)`).
5. **Bindings Go via UniFFI:** o módulo `go/` (`github.com/SaturnCreations/Rhea-Tethys-SDK/go`) expõe os pacotes idiomáticos `rhea` e `tethys` sobre os bindings gerados por `uniffi-bindgen-go` (`cgo`), com `Close()` idempotente que encerra o pool Tokio e libera imediatamente o handle FFI (`Destroy()`), e diretivas `#cgo LDFLAGS` funcionais em dev (`target/release`) e em release (`go/lib/linux_<arch>` / `$ORIGIN`).
6. **Alvo exclusivo Linux:** `x86_64-unknown-linux-gnu` e `aarch64-unknown-linux-gnu`.

## Comandos Essenciais

```bash
# Lint estrito e testes (requer ../Rhea e ../Tethys ao lado)
cargo clippy --workspace --all-targets -- -D warnings
cargo test --workspace

# Build release (.so) e geração dos bindings (Go, Python, Kotlin, Swift)
./scripts/generate-bindings.sh

# Testes do módulo Go (unitários + integração real se ../Rhea e ../Tethys existirem)
(cd go && go test -v ./...)
```

## Releases (GitHub Actions)

Para gerar uma nova release Linux (`x86_64` e `aarch64`) via **Actions → Release (Linux) → Run workflow** na branch `main`:

1. Escolha `bump` (`patch`, `minor`, `major` ou `custom`) e informe `custom_version` se `bump == custom`.
2. O job `prepare` calcula a próxima versão semântica, atualiza `Cargo.toml`/`Cargo.lock`, cria o commit `chore(release): vX.Y.Z` e a tag anotada `vX.Y.Z` e faz `git push origin main --tags` com `GITHUB_TOKEN`.
3. Na mesma execução, o workflow roda `clippy` + `test`, compila as bibliotecas `.so` e bindings Linux (`x86_64-unknown-linux-gnu` e `aarch64-unknown-linux-gnu`) e publica a GitHub Release com `SHA256SUMS` sem sobrescrever releases existentes.
