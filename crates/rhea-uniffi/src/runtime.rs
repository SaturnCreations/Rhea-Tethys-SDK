#![forbid(unsafe_code)]

use std::future::Future;
use std::sync::OnceLock;

use tokio::runtime::{Builder, Runtime};

use crate::error::RheaError;

static RUNTIME: OnceLock<Result<Runtime, String>> = OnceLock::new();

fn runtime() -> Result<&'static Runtime, RheaError> {
    RUNTIME
        .get_or_init(|| {
            Builder::new_multi_thread()
                .enable_all()
                .thread_name("rhea-sdk-worker")
                .build()
                .map_err(|err| format!("failed to initialize Tokio runtime: {err}"))
        })
        .as_ref()
        .map_err(|msg| RheaError::Runtime {
            message: msg.clone(),
        })
}

pub(crate) fn block_on<F: Future>(future: F) -> Result<F::Output, RheaError> {
    Ok(runtime()?.block_on(future))
}
