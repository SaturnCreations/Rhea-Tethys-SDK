use rhea_client::{
    BatchResult, ChunkUploadAck, DamagedChunkInfo, DownloadOptions, DownloadReport, FindPage,
    GcSweepReport, ManifestInfo, PoolHealth, PoolStats, ReadOnlyPartInfo, ReplicaHealth,
    ReplicationHealth, ServerHealth, StepResult, StoreHealth, UploadOptions, UploadReport,
};
use serde::Serialize;

use crate::error::RheaError;

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaPoolStats {
    pub live_connections: u64,
    pub idle_connections: u64,
    pub min_connections: u64,
    pub max_connections: u64,
}

impl From<PoolStats> for RheaPoolStats {
    fn from(stats: PoolStats) -> Self {
        Self {
            live_connections: stats.live_connections as u64,
            idle_connections: stats.idle_connections as u64,
            min_connections: stats.min_connections as u64,
            max_connections: stats.max_connections as u64,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaStepResult {
    pub step_index: u32,
    pub op: String,
    pub duration_us: u64,
    pub result_json: String,
}

impl TryFrom<StepResult> for RheaStepResult {
    type Error = RheaError;

    fn try_from(step: StepResult) -> Result<Self, Self::Error> {
        let result_json =
            serde_json::to_string(&step.result).map_err(|err| RheaError::Transport {
                message: format!("failed to serialize step result to JSON: {err}"),
            })?;
        Ok(Self {
            step_index: step.step_index,
            op: step.op,
            duration_us: step.duration_us,
            result_json,
        })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaBatchResult {
    pub steps: Vec<RheaStepResult>,
}

impl TryFrom<BatchResult> for RheaBatchResult {
    type Error = RheaError;

    fn try_from(batch: BatchResult) -> Result<Self, Self::Error> {
        let steps = batch
            .steps
            .into_iter()
            .map(RheaStepResult::try_from)
            .collect::<Result<Vec<_>, _>>()?;
        Ok(Self { steps })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaManifestInfo {
    pub artifact_id: String,
    pub version: u64,
    pub media_type: String,
    pub created_at_ms: u64,
    pub total_bytes: u64,
    pub manifest_blake3_hex: String,
    pub chunk_digests_hex: Vec<String>,
}

impl From<ManifestInfo> for RheaManifestInfo {
    fn from(info: ManifestInfo) -> Self {
        Self {
            artifact_id: info.artifact_id,
            version: info.version,
            media_type: info.media_type,
            created_at_ms: info.created_at_ms,
            total_bytes: info.total_bytes,
            manifest_blake3_hex: hex::encode(info.manifest_blake3),
            chunk_digests_hex: info.chunk_digests.iter().map(hex::encode).collect(),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaFindPage {
    pub rows_json: Vec<String>,
    pub examined: u64,
    pub next: Option<String>,
}

impl TryFrom<FindPage> for RheaFindPage {
    type Error = RheaError;

    fn try_from(page: FindPage) -> Result<Self, Self::Error> {
        let mut rows_json = Vec::with_capacity(page.rows.len());
        for row in page.rows {
            let encoded =
                serde_json::to_string(&row.fields).map_err(|err| RheaError::Transport {
                    message: format!("failed to serialize find row to JSON: {err}"),
                })?;
            rows_json.push(encoded);
        }
        Ok(Self {
            rows_json,
            examined: page.examined,
            next: page.next,
        })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaGcSweepReport {
    pub live_digests: u64,
    pub reclaimed_chunks: u64,
    pub reclaimed_bytes: u64,
    pub dry_run: bool,
}

impl From<GcSweepReport> for RheaGcSweepReport {
    fn from(report: GcSweepReport) -> Self {
        Self {
            live_digests: report.live_digests,
            reclaimed_chunks: report.reclaimed_chunks,
            reclaimed_bytes: report.reclaimed_bytes,
            dry_run: report.dry_run,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct RheaUploadOptions {
    #[uniffi(default = None)]
    pub chunk_size: Option<u32>,
    #[uniffi(default = None)]
    pub expected_content_blake3_hex: Option<String>,
}

impl RheaUploadOptions {
    pub(crate) fn into_client_options(self) -> Result<UploadOptions, RheaError> {
        let mut opts = UploadOptions::new();
        if let Some(chunk_size) = self.chunk_size {
            if chunk_size == 0 {
                return Err(RheaError::Config {
                    message: "upload chunk_size must be greater than zero".to_owned(),
                });
            }
            opts = opts.with_chunk_size(chunk_size as usize);
        }
        if let Some(digest) =
            decode_optional_digest("expected_content_blake3_hex", self.expected_content_blake3_hex)?
        {
            opts = opts.with_expected_content_blake3(digest);
        }
        Ok(opts)
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaChunkUploadAck {
    pub seq: u64,
    pub digest_hex: String,
    pub len: u64,
    pub deduplicated: bool,
}

impl From<ChunkUploadAck> for RheaChunkUploadAck {
    fn from(ack: ChunkUploadAck) -> Self {
        Self {
            seq: ack.seq,
            digest_hex: hex::encode(ack.digest),
            len: ack.len as u64,
            deduplicated: ack.deduplicated,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaUploadReport {
    pub artifact_id: String,
    pub version: u64,
    pub media_type: String,
    pub total_bytes: u64,
    pub chunk_count: u32,
    pub manifest_blake3_hex: String,
    pub content_blake3_hex: String,
}

impl From<UploadReport> for RheaUploadReport {
    fn from(report: UploadReport) -> Self {
        Self {
            artifact_id: report.artifact_id,
            version: report.version,
            media_type: report.media_type,
            total_bytes: report.total_bytes,
            chunk_count: report.chunk_count,
            manifest_blake3_hex: hex::encode(report.manifest_blake3),
            content_blake3_hex: hex::encode(report.content_blake3),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct RheaDownloadOptions {
    #[uniffi(default = None)]
    pub expected_content_blake3_hex: Option<String>,
    #[uniffi(default = None)]
    pub expected_manifest_blake3_hex: Option<String>,
}

impl RheaDownloadOptions {
    pub(crate) fn into_client_options(self) -> Result<DownloadOptions, RheaError> {
        let mut opts = DownloadOptions::new();
        if let Some(digest) =
            decode_optional_digest("expected_content_blake3_hex", self.expected_content_blake3_hex)?
        {
            opts = opts.with_expected_content_blake3(digest);
        }
        if let Some(digest) = decode_optional_digest(
            "expected_manifest_blake3_hex",
            self.expected_manifest_blake3_hex,
        )? {
            opts = opts.with_expected_manifest_blake3(digest);
        }
        Ok(opts)
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaDownloadReport {
    pub artifact_id: String,
    pub version: u64,
    pub media_type: String,
    pub total_bytes: u64,
    pub chunk_count: u64,
    pub manifest_blake3_hex: String,
    pub content_blake3_hex: String,
}

impl From<DownloadReport> for RheaDownloadReport {
    fn from(report: DownloadReport) -> Self {
        Self {
            artifact_id: report.artifact_id,
            version: report.version,
            media_type: report.media_type,
            total_bytes: report.total_bytes,
            chunk_count: report.chunk_count as u64,
            manifest_blake3_hex: hex::encode(report.manifest_blake3),
            content_blake3_hex: hex::encode(report.content_blake3),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, uniffi::Record)]
pub struct RheaDownloadBytesResult {
    pub data: Vec<u8>,
    pub report: RheaDownloadReport,
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaPoolHealth {
    pub name: String,
    pub queue_capacity: u64,
    pub in_flight: u64,
    pub completed_ops: u64,
    pub rejected_backpressure: u64,
    pub panics_caught: u64,
}

impl From<PoolHealth> for RheaPoolHealth {
    fn from(health: PoolHealth) -> Self {
        Self {
            name: health.name,
            queue_capacity: health.queue_capacity as u64,
            in_flight: health.in_flight,
            completed_ops: health.completed_ops,
            rejected_backpressure: health.rejected_backpressure,
            panics_caught: health.panics_caught,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaDamagedChunkInfo {
    pub digest: String,
    pub reason: String,
}

impl From<DamagedChunkInfo> for RheaDamagedChunkInfo {
    fn from(info: DamagedChunkInfo) -> Self {
        Self {
            digest: info.digest,
            reason: info.reason,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaReadOnlyPartInfo {
    pub part: String,
    pub reason: String,
}

impl From<ReadOnlyPartInfo> for RheaReadOnlyPartInfo {
    fn from(info: ReadOnlyPartInfo) -> Self {
        Self {
            part: info.part,
            reason: info.reason,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaStoreHealth {
    pub chunk_count: u64,
    pub chunk_bytes: u64,
    pub segments: u64,
    pub segment_bytes: u64,
    pub garbage_bytes: u64,
    pub open_files: u64,
    pub manifest_count: u64,
    pub deleted_versions: u64,
    pub pin_count: u64,
    pub active_streams: u64,
    pub last_commit: u64,
    pub log_bytes: u64,
    pub checkpoints: u64,
    pub damaged_chunks: Vec<RheaDamagedChunkInfo>,
    pub damaged_chunk_count: u64,
    pub log_records_damaged: u64,
    pub lost_index_entries: u64,
    pub read_only: Vec<RheaReadOnlyPartInfo>,
}

impl From<StoreHealth> for RheaStoreHealth {
    fn from(store: StoreHealth) -> Self {
        Self {
            chunk_count: store.chunk_count,
            chunk_bytes: store.chunk_bytes,
            segments: store.segments as u64,
            segment_bytes: store.segment_bytes,
            garbage_bytes: store.garbage_bytes,
            open_files: store.open_files as u64,
            manifest_count: store.manifest_count,
            deleted_versions: store.deleted_versions,
            pin_count: store.pin_count,
            active_streams: store.active_streams as u64,
            last_commit: store.last_commit,
            log_bytes: store.log_bytes,
            checkpoints: store.checkpoints,
            damaged_chunks: store
                .damaged_chunks
                .into_iter()
                .map(RheaDamagedChunkInfo::from)
                .collect(),
            damaged_chunk_count: store.damaged_chunk_count as u64,
            log_records_damaged: store.log_records_damaged,
            lost_index_entries: store.lost_index_entries,
            read_only: store
                .read_only
                .into_iter()
                .map(RheaReadOnlyPartInfo::from)
                .collect(),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaReplicaHealth {
    pub id: String,
    pub confirmed_commit: u64,
    pub seen_ms_ago: u64,
}

impl From<ReplicaHealth> for RheaReplicaHealth {
    fn from(replica: ReplicaHealth) -> Self {
        Self {
            id: replica.id,
            confirmed_commit: replica.confirmed_commit,
            seen_ms_ago: replica.seen_ms_ago,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaReplicationHealth {
    pub role: String,
    pub epoch: u64,
    pub peer: String,
    pub synchronous: bool,
    pub connected: bool,
    pub copying: bool,
    pub commits_behind: u64,
    pub last_error: Option<String>,
    pub copies: u64,
    pub repairs: u64,
    pub replicas: Vec<RheaReplicaHealth>,
}

impl From<ReplicationHealth> for RheaReplicationHealth {
    fn from(rep: ReplicationHealth) -> Self {
        Self {
            role: rep.role,
            epoch: rep.epoch,
            peer: rep.peer,
            synchronous: rep.synchronous,
            connected: rep.connected,
            copying: rep.copying,
            commits_behind: rep.commits_behind,
            last_error: rep.last_error,
            copies: rep.copies,
            repairs: rep.repairs,
            replicas: rep
                .replicas
                .into_iter()
                .map(RheaReplicaHealth::from)
                .collect(),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct RheaServerHealth {
    pub pools: Vec<RheaPoolHealth>,
    pub store: RheaStoreHealth,
    pub replication: Option<RheaReplicationHealth>,
}

impl From<ServerHealth> for RheaServerHealth {
    fn from(health: ServerHealth) -> Self {
        Self {
            pools: health.pools.into_iter().map(RheaPoolHealth::from).collect(),
            store: RheaStoreHealth::from(health.store),
            replication: health.replication.map(RheaReplicationHealth::from),
        }
    }
}

pub(crate) fn decode_optional_digest(
    label: &str,
    value: Option<String>,
) -> Result<Option<[u8; 32]>, RheaError> {
    let Some(hex_str) = value else {
        return Ok(None);
    };
    let mut digest = [0u8; 32];
    hex::decode_to_slice(hex_str.trim(), &mut digest).map_err(|err| RheaError::Config {
        message: format!("invalid {label} (expected 64 hex chars for BLAKE3 digest): {err}"),
    })?;
    Ok(Some(digest))
}
