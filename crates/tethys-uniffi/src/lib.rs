#![deny(unsafe_code)]
#![allow(clippy::result_large_err)]
//! UniFFI bindings exposing the official `tethys-client` crate to foreign languages.

mod config;
mod error;
mod runtime;
mod types;

use std::sync::Arc;

use tethys_client::Batch;

pub use config::{TethysConfig, TethysEndpoint};
pub use error::{TethysError, TethysErrorLocation};
pub use types::{
    TethysBatchResult, TethysEngineHealth, TethysPoolHealth, TethysPoolStats,
    TethysQuarantinedInfo, TethysQueryPage, TethysReplicaHealth, TethysReplicationHealth,
    TethysServerHealth, TethysStepOutput, TethysStepResult, TethysStoreHealth, TethysTroubleInfo,
};

uniffi::setup_scaffolding!();

/// Thread-safe, pooled client for Tethys over mandatory TLS 1.3.
#[allow(unsafe_code)]
#[derive(uniffi::Object)]
pub struct TethysClient {
    inner: tethys_client::TethysClient,
}

#[allow(unsafe_code)]
#[uniffi::export]
impl TethysClient {
    /// Connects to the configured Tethys server(s), warms up the internal pool, and starts
    /// automatic heartbeats.
    #[uniffi::constructor]
    pub fn connect(config: TethysConfig) -> Result<Arc<Self>, TethysError> {
        let client_config = config.into_client_config()?;
        let inner = runtime::block_on(tethys_client::TethysClient::connect(client_config))??;
        Ok(Arc::new(Self { inner }))
    }

    /// Returns a snapshot of live and idle connection counts.
    pub fn pool_stats(&self) -> TethysPoolStats {
        TethysPoolStats::from(self.inner.pool_stats())
    }

    /// Sends a heartbeat ping and returns round-trip latency in microseconds.
    pub fn ping_us(&self) -> Result<u64, TethysError> {
        let elapsed = runtime::block_on(self.inner.ping())??;
        Ok(u64::try_from(elapsed.as_micros()).unwrap_or(u64::MAX))
    }

    /// Fetches the server runtime, storage, and replication health snapshot.
    pub fn health(&self) -> Result<TethysServerHealth, TethysError> {
        let health = runtime::block_on(self.inner.health())??;
        Ok(TethysServerHealth::from(health))
    }

    /// Parses, validates locally, and atomically executes a TSL script.
    pub fn execute(&self, tsl: String) -> Result<TethysBatchResult, TethysError> {
        let result = runtime::block_on(self.inner.execute(&tsl))??;
        TethysBatchResult::try_from(result)
    }

    /// Executes a TSL script and returns the structured batch result serialized as JSON.
    pub fn execute_json(&self, tsl: String) -> Result<String, TethysError> {
        let batch = self.execute(tsl)?;
        serde_json::to_string(&batch).map_err(|err| TethysError::Transport {
            message: format!("failed to serialize batch result to JSON: {err}"),
        })
    }

    /// Parses and atomically executes multiple TSL statements in written order as one transaction.
    pub fn execute_batch(&self, statements: Vec<String>) -> Result<TethysBatchResult, TethysError> {
        let mut batch = Batch::new();
        for stmt in &statements {
            batch = batch.append_tsl(stmt).map_err(TethysError::from)?;
        }
        let result = runtime::block_on(self.inner.execute_batch(batch))??;
        TethysBatchResult::try_from(result)
    }

    /// Executes multiple TSL statements atomically and returns the result serialized as JSON.
    pub fn execute_batch_json(&self, statements: Vec<String>) -> Result<String, TethysError> {
        let batch = self.execute_batch(statements)?;
        serde_json::to_string(&batch).map_err(|err| TethysError::Transport {
            message: format!("failed to serialize batch result to JSON: {err}"),
        })
    }

    /// Executes a TSL script containing a `project` statement and returns its paginated rows.
    pub fn query_tsl(&self, tsl: String) -> Result<TethysQueryPage, TethysError> {
        let page = runtime::block_on(self.inner.query_tsl(&tsl))??;
        TethysQueryPage::try_from(page)
    }

    /// Gracefully closes idle connections and stops the background heartbeat task.
    pub fn close(&self) -> Result<(), TethysError> {
        runtime::block_on(self.inner.close())
    }
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use serde_json::json;
    use tethys_client::{BatchResult, ClientError, QueryPage, Row, StepOutput, StepResult};

    use super::*;

    fn base_config() -> TethysConfig {
        TethysConfig {
            addr: "127.0.0.1:7421".to_owned(),
            server_pubkey_hex: "00".repeat(32),
            extra_endpoints: Vec::new(),
            ca_pem: None,
            ca_pem_file: None,
            server_name: None,
            default_namespace: None,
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
        assert!(matches!(err, TethysError::Config { .. }));
    }

    #[test]
    fn config_rejects_both_ca_sources() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("pem".to_owned());
        cfg.ca_pem_file = Some("/tmp/ca.pem".to_owned());
        let err = cfg
            .into_client_config()
            .expect_err("both CA sources should fail");
        assert!(matches!(err, TethysError::Config { .. }));
    }

    #[test]
    fn config_rejects_partial_mtls() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("pem".to_owned());
        cfg.mtls_key_file = Some("/tmp/client.key".to_owned());
        let err = cfg.into_client_config().expect_err("partial mTLS should fail");
        assert!(matches!(err, TethysError::Config { .. }));
    }

    #[test]
    fn config_builds_with_valid_fields() {
        let mut cfg = base_config();
        cfg.ca_pem = Some("-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----".to_owned());
        cfg.default_namespace = Some("app".to_owned());
        cfg.shared_secret = Some(b"secret".to_vec());
        cfg.operation_timeout_ms = Some(5_000);
        cfg.heartbeat_interval_ms = Some(15_000);
        cfg.min_connections = Some(1);
        cfg.max_connections = Some(8);
        assert!(cfg.into_client_config().is_ok());
    }

    #[test]
    fn batch_result_converts_and_serializes_to_json() {
        let mut row_fields = BTreeMap::new();
        row_fields.insert("id".to_owned(), json!(1));
        row_fields.insert("name".to_owned(), json!("alice"));

        let raw = BatchResult {
            steps: vec![
                StepResult {
                    step_index: 0,
                    op: "use_ns".to_owned(),
                    duration_us: 12,
                    output: StepOutput::NamespaceSelected {
                        active_namespace: "app".to_owned(),
                    },
                },
                StepResult {
                    step_index: 1,
                    op: "project".to_owned(),
                    duration_us: 45,
                    output: StepOutput::Projected(QueryPage {
                        table: "app::users".to_owned(),
                        rows: vec![Row::from_fields(row_fields)],
                        next_cursor: None,
                        access: "primary_scan".to_owned(),
                        examined: 1,
                    }),
                },
            ],
        };

        let converted = TethysBatchResult::try_from(raw).expect("conversion should succeed");
        assert_eq!(converted.steps.len(), 2);
        let serialized = serde_json::to_string(&converted).expect("JSON serialization should work");
        assert!(serialized.contains("app::users"));
        assert!(serialized.contains("alice"));
    }

    #[test]
    fn error_mapping_preserves_variants() {
        assert_eq!(
            TethysError::from(ClientError::PoolClosed),
            TethysError::PoolClosed
        );
        assert!(matches!(
            TethysError::from(ClientError::Timeout {
                operation: "exec_tsl".to_owned(),
                timeout_ms: 2000,
                message: "deadline exceeded".to_owned(),
            }),
            TethysError::Timeout {
                timeout_ms: 2000,
                ..
            }
        ));
    }

    #[test]
    fn runtime_executes_async_block() {
        let value = runtime::block_on(async { "ok" }).expect("runtime should succeed");
        assert_eq!(value, "ok");
    }
}
