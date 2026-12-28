use std::time::Duration;

use tethys_client::{ClientConfig, ClientConfigBuilder, Endpoint};

use crate::error::TethysError;

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct TethysEndpoint {
    pub addr: String,
    pub server_pubkey_hex: String,
    #[uniffi(default = None)]
    pub server_name: Option<String>,
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct TethysConfig {
    pub addr: String,
    pub server_pubkey_hex: String,
    #[uniffi(default = [])]
    pub extra_endpoints: Vec<TethysEndpoint>,
    #[uniffi(default = None)]
    pub ca_pem: Option<String>,
    #[uniffi(default = None)]
    pub ca_pem_file: Option<String>,
    #[uniffi(default = None)]
    pub server_name: Option<String>,
    #[uniffi(default = None)]
    pub default_namespace: Option<String>,
    #[uniffi(default = None)]
    pub identity_pem: Option<String>,
    #[uniffi(default = None)]
    pub identity_pem_file: Option<String>,
    #[uniffi(default = None)]
    pub mtls_cert_pem: Option<String>,
    #[uniffi(default = None)]
    pub mtls_key_pem: Option<String>,
    #[uniffi(default = None)]
    pub mtls_cert_file: Option<String>,
    #[uniffi(default = None)]
    pub mtls_key_file: Option<String>,
    #[uniffi(default = None)]
    pub shared_secret: Option<Vec<u8>>,
    #[uniffi(default = None)]
    pub tcp_nodelay: Option<bool>,
    #[uniffi(default = None)]
    pub connect_timeout_ms: Option<u64>,
    #[uniffi(default = None)]
    pub handshake_timeout_ms: Option<u64>,
    #[uniffi(default = None)]
    pub operation_timeout_ms: Option<u64>,
    #[uniffi(default = None)]
    pub heartbeat_interval_ms: Option<u64>,
    #[uniffi(default = None)]
    pub min_connections: Option<u32>,
    #[uniffi(default = None)]
    pub max_connections: Option<u32>,
    #[uniffi(default = None)]
    pub max_frame_payload: Option<u32>,
    #[uniffi(default = None)]
    pub max_retries: Option<u32>,
}

impl TethysConfig {
    pub(crate) fn into_client_config(self) -> Result<ClientConfig, TethysError> {
        let mut builder = ClientConfigBuilder::new();

        let primary = build_endpoint(&self.addr, &self.server_pubkey_hex, None)?;
        builder = builder.add_endpoint(primary);
        for ep in &self.extra_endpoints {
            builder = builder.add_endpoint(build_endpoint(
                &ep.addr,
                &ep.server_pubkey_hex,
                ep.server_name.as_deref(),
            )?);
        }

        match (self.ca_pem, self.ca_pem_file) {
            (Some(pem), None) => builder = builder.ca_pem(pem),
            (None, Some(path)) => builder = builder.ca_pem_file(path),
            (Some(_), Some(_)) => {
                return Err(TethysError::Config {
                    message: "provide either ca_pem or ca_pem_file, not both".to_owned(),
                });
            }
            (None, None) => {
                return Err(TethysError::Config {
                    message: "either ca_pem or ca_pem_file is required".to_owned(),
                });
            }
        }

        if let Some(name) = self.server_name {
            builder = builder.server_name(name);
        }
        if let Some(ns) = self.default_namespace {
            builder = builder.default_namespace(ns);
        }

        match (self.identity_pem, self.identity_pem_file) {
            (Some(pem), None) => builder = builder.identity_pem(pem),
            (None, Some(path)) => builder = builder.identity_pem_file(path),
            (Some(_), Some(_)) => {
                return Err(TethysError::Config {
                    message: "provide either identity_pem or identity_pem_file, not both"
                        .to_owned(),
                });
            }
            (None, None) => {}
        }

        let has_mtls_pem = self.mtls_cert_pem.is_some() || self.mtls_key_pem.is_some();
        let has_mtls_file = self.mtls_cert_file.is_some() || self.mtls_key_file.is_some();
        match (
            has_mtls_pem,
            has_mtls_file,
            self.mtls_cert_pem,
            self.mtls_key_pem,
            self.mtls_cert_file,
            self.mtls_key_file,
        ) {
            (true, true, ..) => {
                return Err(TethysError::Config {
                    message: "provide either mTLS PEM strings or mTLS file paths, not both"
                        .to_owned(),
                });
            }
            (true, false, Some(cert), Some(key), _, _) => {
                builder = builder.mtls_pem(cert, key);
            }
            (true, false, ..) => {
                return Err(TethysError::Config {
                    message: "both mtls_cert_pem and mtls_key_pem are required for mTLS PEM"
                        .to_owned(),
                });
            }
            (false, true, _, _, Some(cert), Some(key)) => {
                builder = builder.mtls_files(cert, key);
            }
            (false, true, ..) => {
                return Err(TethysError::Config {
                    message: "both mtls_cert_file and mtls_key_file are required for mTLS files"
                        .to_owned(),
                });
            }
            (false, false, ..) => {}
        }

        if let Some(secret) = self.shared_secret {
            builder = builder.shared_secret(secret);
        }
        if let Some(nodelay) = self.tcp_nodelay {
            builder = builder.tcp_nodelay(nodelay);
        }
        if let Some(ms) = self.connect_timeout_ms {
            builder = builder.connect_timeout(Duration::from_millis(ms));
        }
        if let Some(ms) = self.handshake_timeout_ms {
            builder = builder.handshake_timeout(Duration::from_millis(ms));
        }
        if let Some(ms) = self.operation_timeout_ms {
            builder = builder.operation_timeout(Duration::from_millis(ms));
        }
        if let Some(ms) = self.heartbeat_interval_ms {
            builder = builder.heartbeat_interval(Duration::from_millis(ms));
        }
        if let Some(min) = self.min_connections {
            builder = builder.min_connections(min as usize);
        }
        if let Some(max) = self.max_connections {
            builder = builder.max_connections(max as usize);
        }
        if let Some(max_frame) = self.max_frame_payload {
            builder = builder.max_frame_payload(max_frame);
        }
        if let Some(retries) = self.max_retries {
            builder = builder.max_retries(retries as usize);
        }

        builder.build().map_err(TethysError::from)
    }
}

fn build_endpoint(
    addr: &str,
    server_pubkey_hex: &str,
    server_name: Option<&str>,
) -> Result<Endpoint, TethysError> {
    let mut ep = Endpoint::from_pubkey_hex(addr, server_pubkey_hex).map_err(TethysError::from)?;
    if let Some(name) = server_name {
        ep = ep.with_server_name(name);
    }
    Ok(ep)
}
