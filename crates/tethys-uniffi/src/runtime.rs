#![forbid(unsafe_code)]

use std::future::Future;
use std::sync::OnceLock;

use tokio::runtime::{Builder, Runtime};

use crate::error::TethysError;

static RUNTIME: OnceLock<Result<Runtime, String>> = OnceLock::new();

fn runtime() -> Result<&'static Runtime, TethysError> {
    RUNTIME
        .get_or_init(|| {
            Builder::new_multi_thread()
                .enable_all()
                .thread_name("tethys-sdk-worker")
                .build()
                .map_err(|err| format!("failed to initialize Tokio runtime: {err}"))
        })
        .as_ref()
        .map_err(|msg| TethysError::Runtime {
            message: msg.clone(),
        })
}

pub(crate) fn block_on<F: Future>(future: F) -> Result<F::Output, TethysError> {
    Ok(runtime()?.block_on(future))
}
