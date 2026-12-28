# Rhea-Tethys SDK (UniFFI)

Workspace Rust que expõe os clientes oficiais `rhea-client` e `tethys-client` via **UniFFI** para outras linguagens (Python, Kotlin e Swift), com foco em **Linux (`x86_64` e `aarch64`)** e **zero duplicação de protocolo**.

## Arquitetura

```text
Rhea-Tethys-SDK/
├── Cargo.toml                  # Workspace Cargo (edition 2024, MSRV 1.100)
├── crates/
│   ├── rhea-uniffi/            # Wrapper UniFFI fino (cdylib + rlib) sobre rhea-client
│   ├── tethys-uniffi/          # Wrapper UniFFI fino (cdylib + rlib) sobre tethys-client
│   └── uniffi-bindgen/         # Gerador CLI de bindings usando uniffi::uniffi_bindgen_main()
├── scripts/
│   └── generate-bindings.sh    # Build release + geração de bindings Python/Kotlin/Swift
└── .github/workflows/
    └── release.yml             # CI Linux multi-arch + release com SHA256SUMS
```

### Decisões principais
- **Zero duplicação de protocolo:** `rhea-client` e `tethys-client` são importados diretamente de `../Rhea/crates/rhea-client` e `../Tethys/crates/tethys-client` em desenvolvimento local (com os blocos `git = "https://github.com/SaturnCreations/..."` preparados e comentados no `Cargo.toml`).
- **Runtime Tokio encapsulado:** cada wrapper mantém um runtime multi-thread próprio via `OnceLock`, permitindo chamadas transparentes a partir de linguagens síncronas ou assíncronas.
- **Segurança de memória:** código próprio sem `unsafe` (`#![forbid(unsafe_code)]` em `uniffi-bindgen` e nos módulos `runtime.rs`; `#![deny(unsafe_code)]` nos crates UniFFI com `#[allow(unsafe_code)]` restrito apenas aos pontos de expansão de macros do `uniffi`).
- **Erros tipados:** `RheaError` e `TethysError` mapeiam `ClientError` sem vazar tipos internos do Rust.
- **Streaming para arquivos grandes (Rhea):** `upload_file` e `download_file` recebem apenas `path: String` e fazem streaming via `tokio::fs::File` com verificação BLAKE3 ponta a ponta, sem carregar o arquivo inteiro na fronteira FFI.

## Desenvolvimento e validação local

Pré-requisitos: repositórios irmãos `../Rhea` e `../Tethys` ao lado de `Rhea-Tethys-SDK/`, e Rust 1.100+.

```bash
# Lint estrito (zero warnings)
cargo clippy --workspace --all-targets -- -D warnings

# Testes unitários
cargo test --workspace

# Build release + geração de bindings (Python, Kotlin, Swift) em generated/
./scripts/generate-bindings.sh
```

O diretório `generated/` contém os bindings gerados e cópias dos `.so` em `generated/python/` (ignorado pelo `.gitignore`).

## Exemplos em Python

Após rodar `./scripts/generate-bindings.sh`, execute com `PYTHONPATH=generated/python`:

### TethysClient

```python
from tethys_uniffi import TethysClient, TethysConfig

config = TethysConfig(
    addr="127.0.0.1:7421",
    server_pubkey_hex="<64-hex-chars>",
    ca_pem_file="/etc/tethys/ca.pem",
    default_namespace="app",
    shared_secret=b"meu-segredo",
    connect_timeout_ms=5_000,
    operation_timeout_ms=10_000,
    heartbeat_interval_ms=60_000,
)

client = TethysClient.connect(config)
try:
    result_json = client.execute_batch_json([
        'create ns "app"',
        'use ns "app"',
        'define table users (id: U64 primary, name: String)',
        'insert into users (id: 1u64, name: "Alice")',
    ])
    page = client.query_tsl('project users |> limit 10u64')
    print(result_json, page.rows_json)
finally:
    client.close()
```

### RheaClient (bytes e streaming por arquivo)

```python
from rhea_uniffi import RheaClient, RheaConfig

config = RheaConfig(
    addr="127.0.0.1:7420",
    server_pubkey_hex="<64-hex-chars>",
    ca_pem_file="/etc/rhea/ca.pem",
    shared_secret=b"meu-segredo",
    connect_timeout_ms=5_000,
    operation_timeout_ms=10_000,
    heartbeat_interval_ms=60_000,
)

client = RheaClient.connect(config)
try:
    # Upload/download em memória (objetos menores)
    up = client.upload_bytes("notes/hello.txt", "text/plain", b"hello rhea", None)
    dl = client.download_bytes(up.artifact_id, up.version, None)
    print(dl.data.decode("utf-8"), dl.report.content_blake3_hex)

    # Upload/download via streaming em disco (arquivos grandes)
    big = client.upload_file("backups/archive.tar.zst", "application/zstd", "/tmp/archive.tar.zst", None)
    client.download_file(big.artifact_id, big.version, "/tmp/archive-copy.tar.zst", None)
finally:
    client.close()
```

## CI e Releases (Linux)

O workflow `.github/workflows/release.yml` compila para `x86_64-unknown-linux-gnu` e `aarch64-unknown-linux-gnu`, clona os repositórios privados `Rhea` e `Tethys` usando o secret `SDK_DEPS_TOKEN`, executa `clippy` + `test`, gera os bindings e publica os arquivos `.tar.gz` acompanhados de `SHA256SUMS` na Release do GitHub ao criar uma tag `v*`.
