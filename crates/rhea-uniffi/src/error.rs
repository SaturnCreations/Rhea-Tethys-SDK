use rhea_client::ClientError;

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct RheaErrorLocation {
    pub line: u32,
    pub column: u32,
    pub length: u32,
    pub snippet: Option<String>,
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Error, thiserror::Error)]
pub enum RheaError {
    #[error("configuration error: {message}")]
    Config { message: String },
    #[error("transport error: {message}")]
    Transport { message: String },
    #[error("TLS 1.3 error: {message}")]
    Tls { message: String },
    #[error("authentication error: {message}")]
    Auth { message: String },
    #[error("timeout during {operation} ({timeout_ms} ms): {message}")]
    Timeout {
        operation: String,
        timeout_ms: u64,
        message: String,
    },
    #[error("dialect error [{code}]: {message}")]
    Dialect {
        code: String,
        message: String,
        location: Option<RheaErrorLocation>,
        expected_type: Option<String>,
        received_type: Option<String>,
        step_index: Option<u32>,
        hint: Option<String>,
    },
    #[error("integrity error: {message}")]
    Integrity { message: String },
    #[error("server error [{code}]: {message}")]
    Server {
        code: String,
        message: String,
        step_index: Option<u32>,
        hint: Option<String>,
    },
    #[error("client pool is closed")]
    PoolClosed,
    #[error("I/O error: {message}")]
    Io { message: String },
    #[error("runtime error: {message}")]
    Runtime { message: String },
}

impl From<ClientError> for RheaError {
    fn from(err: ClientError) -> Self {
        match err {
            ClientError::Config { message } => Self::Config { message },
            ClientError::Transport { message } => Self::Transport { message },
            ClientError::Tls { message } => Self::Tls { message },
            ClientError::Auth { message } => Self::Auth { message },
            ClientError::Timeout {
                operation,
                timeout_ms,
                message,
            } => Self::Timeout {
                operation,
                timeout_ms,
                message,
            },
            ClientError::Dialect(detail) => Self::Dialect {
                code: detail.code,
                message: detail.message,
                location: detail.location.map(|loc| RheaErrorLocation {
                    line: loc.line,
                    column: loc.column,
                    length: loc.length,
                    snippet: loc.snippet,
                }),
                expected_type: detail.expected_type,
                received_type: detail.received_type,
                step_index: detail.step_index,
                hint: detail.hint,
            },
            ClientError::Integrity { message } => Self::Integrity { message },
            ClientError::Server(detail) => Self::Server {
                code: detail.code,
                message: detail.message,
                step_index: detail.step_index,
                hint: detail.hint,
            },
            ClientError::PoolClosed => Self::PoolClosed,
        }
    }
}
