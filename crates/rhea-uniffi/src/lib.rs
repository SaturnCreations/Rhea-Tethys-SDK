#![deny(unsafe_code)]
#![allow(clippy::result_large_err)]
//! UniFFI bindings exposing the official `rhea-client` crate to foreign languages.

mod config;
mod error;
mod runtime;
mod types;

use std::io::Cursor;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};

use rhea_client::{ArtifactDownloadStream, ArtifactUploader};
use tokio::fs::File;
use tokio::sync::Mutex;

pub use config::{RheaConfig, RheaEndpoint};
pub use error::{RheaError, RheaErrorLocation};
pub use types::{
    RheaBatchResult, RheaChunkUploadAck, RheaDamagedChunkInfo, RheaDownloadBytesResult,
    RheaDownloadOptions, RheaDownloadReport, RheaFindPage, RheaGcSweepReport, RheaManifestInfo,
    RheaPoolHealth, RheaPoolStats, RheaReadOnlyPartInfo, RheaReplicaHealth, RheaReplicationHealth,
    RheaServerHealth, RheaStepResult, RheaStoreHealth, RheaUploadOptions, RheaUploadReport,
};

uniffi::setup_scaffolding!();

/// Thread-safe, pooled client for Rhea over mandatory TLS 1.3.
#[allow(unsafe_code)]
#[derive(uniffi::Object)]
pub struct RheaClient {
    inner: rhea_client::RheaClient,
}

#[allow(unsafe_code)]
#[uniffi::export]
impl RheaClient {
    /// Connects to the configured Rhea server(s), warms up the internal pool, and starts
    /// automatic heartbeats.
    #[uniffi::constructor]
    pub fn connect(config: RheaConfig) -> Result<Arc<Self>, RheaError> {
        let client_config = config.into_client_config()?;
        let inner = runtime::block_on(rhea_client::RheaClient::connect(client_config))??;
        Ok(Arc::new(Self { inner }))
    }

    /// Returns a snapshot of live and idle connection counts.
    pub fn pool_stats(&self) -> RheaPoolStats {
        RheaPoolStats::from(self.inner.pool_stats())
    }

    /// Sends a heartbeat ping and returns round-trip latency in microseconds.
    pub fn ping_us(&self) -> Result<u64, RheaError> {
        let elapsed = runtime::block_on(self.inner.ping())??;
        Ok(u64::try_from(elapsed.as_micros()).unwrap_or(u64::MAX))
    }

    /// Fetches the server runtime, storage, and replication health snapshot.
    pub fn health(&self) -> Result<RheaServerHealth, RheaError> {
        let health = runtime::block_on(self.inner.health())??;
        Ok(RheaServerHealth::from(health))
    }

    /// Parses, type-checks locally, and executes an RSL script strictly in written order.
    pub fn execute(&self, rsl: String) -> Result<RheaBatchResult, RheaError> {
        let result = runtime::block_on(self.inner.execute(&rsl))??;
        RheaBatchResult::try_from(result)
    }

    /// Executes an RSL script and returns the structured batch result serialized as JSON.
    pub fn execute_json(&self, rsl: String) -> Result<String, RheaError> {
        let batch = self.execute(rsl)?;
        serde_json::to_string(&batch).map_err(|err| RheaError::Transport {
            message: format!("failed to serialize batch result to JSON: {err}"),
        })
    }

    /// Executes an RSL script containing a `find` statement and returns a paginated result.
    pub fn find_rsl(&self, rsl: String) -> Result<RheaFindPage, RheaError> {
        let page = runtime::block_on(self.inner.find_rsl(&rsl))??;
        RheaFindPage::try_from(page)
    }

    /// Reads an artifact manifest and verifies its `RHEA-MANIFEST-V1` BLAKE3 digest locally.
    pub fn read_manifest(
        &self,
        artifact_id: String,
        version: u64,
    ) -> Result<RheaManifestInfo, RheaError> {
        let manifest = runtime::block_on(self.inner.read_manifest(&artifact_id, version))??;
        Ok(RheaManifestInfo::from(manifest))
    }

    /// Asks the server to verify the stored chunks and manifest digest of an artifact version.
    pub fn verify_manifest(&self, artifact_id: String, version: u64) -> Result<bool, RheaError> {
        Ok(runtime::block_on(self.inner.verify_manifest(&artifact_id, version))??)
    }

    pub fn tag_artifact(
        &self,
        artifact_id: String,
        version: u64,
        key: String,
        value: String,
    ) -> Result<(), RheaError> {
        runtime::block_on(self.inner.tag_artifact(&artifact_id, version, &key, &value))??;
        Ok(())
    }

    pub fn untag_artifact(
        &self,
        artifact_id: String,
        version: u64,
        key: String,
    ) -> Result<(), RheaError> {
        runtime::block_on(self.inner.untag_artifact(&artifact_id, version, &key))??;
        Ok(())
    }

    pub fn pin_artifact(
        &self,
        artifact_id: String,
        version: u64,
        label: String,
    ) -> Result<(), RheaError> {
        runtime::block_on(self.inner.pin_artifact(&artifact_id, version, &label))??;
        Ok(())
    }

    pub fn unpin_artifact(
        &self,
        artifact_id: String,
        version: u64,
        label: String,
    ) -> Result<(), RheaError> {
        runtime::block_on(self.inner.unpin_artifact(&artifact_id, version, &label))??;
        Ok(())
    }

    /// Requests a signed `ArtifactRefV1` token for the given artifact version.
    pub fn issue_ref(
        &self,
        artifact_id: String,
        version: u64,
        ttl_ms: u64,
    ) -> Result<String, RheaError> {
        let token_ref = runtime::block_on(self.inner.issue_ref(&artifact_id, version, ttl_ms))??;
        token_ref.encode_token().map_err(|diag| RheaError::Transport {
            message: format!("failed to encode artifact_ref token: {}", diag.message()),
        })
    }

    pub fn delete_version(&self, artifact_id: String, version: u64) -> Result<(), RheaError> {
        runtime::block_on(self.inner.delete_version(&artifact_id, version))??;
        Ok(())
    }

    pub fn gc_sweep(&self, dry_run: bool) -> Result<RheaGcSweepReport, RheaError> {
        let report = runtime::block_on(self.inner.gc_sweep(dry_run))??;
        Ok(RheaGcSweepReport::from(report))
    }

    /// Uploads an artifact from an in-memory byte buffer (suitable for smaller objects).
    pub fn upload_bytes(
        &self,
        artifact_id: String,
        media_type: String,
        data: Vec<u8>,
        options: Option<RheaUploadOptions>,
    ) -> Result<RheaUploadReport, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::UploadOptions::default(),
        };
        let reader = Cursor::new(data);
        let report = runtime::block_on(self.inner.upload_reader_with_options(
            &artifact_id,
            &media_type,
            reader,
            opts,
        ))??;
        Ok(RheaUploadReport::from(report))
    }

    /// Downloads an artifact into memory with chunk, manifest, and content BLAKE3 verification.
    pub fn download_bytes(
        &self,
        artifact_id: String,
        version: u64,
        options: Option<RheaDownloadOptions>,
    ) -> Result<RheaDownloadBytesResult, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::DownloadOptions::default(),
        };
        let mut buffer = Vec::new();
        let report = runtime::block_on(self.inner.download_writer_with_options(
            &artifact_id,
            version,
            &mut buffer,
            opts,
        ))??;
        Ok(RheaDownloadBytesResult {
            data: buffer,
            report: RheaDownloadReport::from(report),
        })
    }

    /// Streams an artifact directly from disk using constant memory and end-to-end BLAKE3 checks.
    pub fn upload_file(
        &self,
        artifact_id: String,
        media_type: String,
        path: String,
        options: Option<RheaUploadOptions>,
    ) -> Result<RheaUploadReport, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::UploadOptions::default(),
        };
        let report = runtime::block_on(async {
            let file = File::open(&path).await.map_err(|err| RheaError::Io {
                message: format!("failed to open '{path}' for upload: {err}"),
            })?;
            self.inner
                .upload_reader_with_options(&artifact_id, &media_type, file, opts)
                .await
                .map_err(RheaError::from)
        })??;
        Ok(RheaUploadReport::from(report))
    }

    /// Streams an artifact directly to disk using constant memory and end-to-end BLAKE3 checks.
    pub fn download_file(
        &self,
        artifact_id: String,
        version: u64,
        path: String,
        options: Option<RheaDownloadOptions>,
    ) -> Result<RheaDownloadReport, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::DownloadOptions::default(),
        };
        let report = runtime::block_on(async {
            let mut file = File::create(&path).await.map_err(|err| RheaError::Io {
                message: format!("failed to create '{path}' for download: {err}"),
            })?;
            self.inner
                .download_writer_with_options(&artifact_id, version, &mut file, opts)
                .await
                .map_err(RheaError::from)
        })??;
        Ok(RheaDownloadReport::from(report))
    }

    /// Opens an incremental chunk-by-chunk streaming upload using constant `O(chunk_size)` memory
    /// and per-chunk + manifest BLAKE3 verification.
    pub fn open_upload(
        &self,
        artifact_id: String,
        media_type: String,
        options: Option<RheaUploadOptions>,
    ) -> Result<Arc<RheaUploadStream>, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::UploadOptions::default(),
        };
        let uploader = runtime::block_on(self.inner.begin_upload(&artifact_id, &media_type, opts))??;
        let chunk_size = u32::try_from(uploader.chunk_size()).unwrap_or(u32::MAX);
        Ok(Arc::new(RheaUploadStream {
            chunk_size,
            bytes_sent: AtomicU64::new(0),
            inner: Mutex::new(Some(uploader)),
        }))
    }

    /// Opens an incremental chunk-by-chunk streaming download with per-range, per-chunk,
    /// manifest, and full-content BLAKE3 verification.
    pub fn open_download(
        &self,
        artifact_id: String,
        version: u64,
        options: Option<RheaDownloadOptions>,
    ) -> Result<Arc<RheaDownloadStream>, RheaError> {
        let opts = match options {
            Some(opt) => opt.into_client_options()?,
            None => rhea_client::DownloadOptions::default(),
        };
        let stream = runtime::block_on(
            self.inner
                .open_download_stream_with_options(&artifact_id, version, opts),
        )??;
        let manifest = RheaManifestInfo::from(stream.manifest().clone());
        Ok(Arc::new(RheaDownloadStream {
            manifest,
            inner: Mutex::new(Some(stream)),
        }))
    }

    /// Gracefully closes idle connections and stops the background heartbeat task.
    pub fn close(&self) -> Result<(), RheaError> {
        runtime::block_on(self.inner.close())
    }
}

/// Incremental streaming upload handle that verifies every chunk and the sealed manifest via BLAKE3.
#[allow(unsafe_code)]
#[derive(uniffi::Object)]
pub struct RheaUploadStream {
    chunk_size: u32,
    bytes_sent: AtomicU64,
    inner: Mutex<Option<ArtifactUploader>>,
}

#[allow(unsafe_code)]
#[uniffi::export]
impl RheaUploadStream {
    /// Maximum negotiated chunk size in bytes for this upload stream.
    pub fn chunk_size(&self) -> u32 {
        self.chunk_size
    }

    /// Total payload bytes acknowledged by the server so far.
    pub fn bytes_sent(&self) -> u64 {
        self.bytes_sent.load(Ordering::Acquire)
    }

    /// Uploads a byte slice as one or more frame-sized chunks, verifying every server BLAKE3 ack.
    pub fn write_chunk(&self, data: Vec<u8>) -> Result<Vec<RheaChunkUploadAck>, RheaError> {
        let acks = runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let uploader = guard.as_mut().ok_or_else(|| RheaError::Transport {
                message: "upload stream is already finished or closed".to_owned(),
            })?;
            let acks = uploader.write_chunk(&data).await.map_err(RheaError::from)?;
            self.bytes_sent
                .store(uploader.bytes_sent(), Ordering::Release);
            Ok::<_, RheaError>(acks)
        })??;
        Ok(acks.into_iter().map(RheaChunkUploadAck::from).collect())
    }

    /// Seals the uploaded artifact on the server and verifies full content and manifest BLAKE3.
    pub fn finish(&self) -> Result<RheaUploadReport, RheaError> {
        let report = runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let uploader = guard.take().ok_or_else(|| RheaError::Transport {
                message: "upload stream is already finished or closed".to_owned(),
            })?;
            let report = uploader.finish().await.map_err(RheaError::from)?;
            self.bytes_sent.store(report.total_bytes, Ordering::Release);
            Ok::<_, RheaError>(report)
        })??;
        Ok(RheaUploadReport::from(report))
    }

    /// Aborts an unfinished upload stream and releases its underlying pooled connection.
    pub fn abort(&self) -> Result<(), RheaError> {
        runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let _ = guard.take();
        })
    }
}

/// Incremental streaming download handle that verifies every chunk, manifest, and full content via BLAKE3.
#[allow(unsafe_code)]
#[derive(uniffi::Object)]
pub struct RheaDownloadStream {
    manifest: RheaManifestInfo,
    inner: Mutex<Option<ArtifactDownloadStream>>,
}

#[allow(unsafe_code)]
#[uniffi::export]
impl RheaDownloadStream {
    /// Returns the locally verified manifest metadata for this download stream.
    pub fn manifest(&self) -> RheaManifestInfo {
        self.manifest.clone()
    }

    /// Reads and verifies the next chunk, returning `None` once all chunks have been consumed.
    pub fn next_chunk(&self) -> Result<Option<Vec<u8>>, RheaError> {
        runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let stream = guard.as_mut().ok_or_else(|| RheaError::Transport {
                message: "download stream is already finished or closed".to_owned(),
            })?;
            stream.next_chunk().await.map_err(RheaError::from)
        })?
    }

    /// Verifies completion and returns the final download report after all chunks have been read.
    pub fn finish(&self) -> Result<RheaDownloadReport, RheaError> {
        let report = runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let stream = guard.take().ok_or_else(|| RheaError::Transport {
                message: "download stream is already finished or closed".to_owned(),
            })?;
            stream.finish().map_err(RheaError::from)
        })??;
        Ok(RheaDownloadReport::from(report))
    }

    /// Releases the download stream immediately.
    pub fn close(&self) -> Result<(), RheaError> {
        runtime::block_on(async {
            let mut guard = self.inner.lock().await;
            let _ = guard.take();
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use rhea_client::ClientError;

    fn base_config() -> RheaConfig {
        RheaConfig {
            addr: "127.0.0.1:7420".to_owned(),
            server_pubkey_hex: "00".repeat(32),
            extra_endpoints: Vec::new(),
            ca_pem: None,
            ca_pem_file: None,
            server_name: None,
            identity_pem: None,
            identity_pem_file: None,
            mtls_cert_pem: None,
            mtls_key_pem: None,
            mtls_cert_file: None,
            mtls_key_file: None,
            shared_secret: None,
            tcp_nodelay: None,
            connect_timeout_ms: None,
            handshake_timeout_ms: None,
            operation_timeout_ms: None,
            heartbeat_interval_ms: None,
            min_connections: None,
            max_connections: None,
            max_frame_payload: None,
            max_retries: None,
        }
    }

    #[test]
    fn config_requires_ca_source() {
        let err = base_config()
            .into_client_config()
            .expect_err("missing CA should fail");
        assert!(matches!(err, RheaError::Config { .. }));
    }

    #[test]
    fn config_rejects_both_ca_sources() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("pem".to_owned());
        cfg.ca_pem_file = Some("/tmp/ca.pem".to_owned());
        let err = cfg
            .into_client_config()
            .expect_err("both CA sources should fail");
        assert!(matches!(err, RheaError::Config { .. }));
    }

    #[test]
    fn config_rejects_partial_mtls() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("pem".to_owned());
        cfg.mtls_cert_pem = Some("cert".to_owned());
        let err = cfg.into_client_config().expect_err("partial mTLS should fail");
        assert!(matches!(err, RheaError::Config { .. }));
    }

    #[test]
    fn config_builds_with_valid_fields() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----".to_owned());
        cfg.shared_secret = Some(b"secret".to_vec());
        cfg.connect_timeout_ms = Some(1500);
        cfg.heartbeat_interval_ms = Some(30_000);
        cfg.min_connections = Some(1);
        cfg.max_connections = Some(4);
        assert!(cfg.into_client_config().is_ok());
    }

    #[test]
    fn upload_and_download_options_validate_inputs() {
        let zero_chunk = RheaUploadOptions {
            chunk_size: Some(0),
            expected_content_blake3_hex: None,
        };
        assert!(matches!(
            zero_chunk.into_client_options(),
            Err(RheaError::Config { .. })
        ));

        let bad_digest = RheaDownloadOptions {
            expected_content_blake3_hex: Some("not-hex".to_owned()),
            expected_manifest_blake3_hex: None,
        };
        assert!(matches!(
            bad_digest.into_client_options(),
            Err(RheaError::Config { .. })
        ));

        let ok_digest = "ab".repeat(32);
        let opts = RheaDownloadOptions {
            expected_content_blake3_hex: Some(ok_digest.clone()),
            expected_manifest_blake3_hex: Some(ok_digest),
        }
        .into_client_options()
        .expect("valid digest hex should parse");
        assert!(opts.expected_content_blake3.is_some());
        assert!(opts.expected_manifest_blake3.is_some());
    }

    #[test]
    fn error_mapping_preserves_variants() {
        assert_eq!(RheaError::from(ClientError::PoolClosed), RheaError::PoolClosed);
        assert!(matches!(
            RheaError::from(ClientError::Timeout {
                operation: "ping".to_owned(),
                timeout_ms: 500,
                message: "deadline exceeded".to_owned(),
            }),
            RheaError::Timeout { timeout_ms: 500, .. }
        ));
    }

    #[test]
    fn runtime_executes_async_block() {
        let value = runtime::block_on(async { 42u32 }).expect("runtime should succeed");
        assert_eq!(value, 42);
    }
}
