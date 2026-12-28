use serde::Serialize;
use tethys_client::{
    BatchResult, EngineHealth, PoolHealth, PoolStats, QuarantinedInfo, QueryPage, ReplicaHealth,
    ReplicationHealth, ServerHealth, StepOutput, StepResult, StoreHealth, TroubleInfo,
};

use crate::error::TethysError;

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysPoolStats {
    pub live_connections: u64,
    pub idle_connections: u64,
    pub min_connections: u64,
    pub max_connections: u64,
}

impl From<PoolStats> for TethysPoolStats {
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
pub struct TethysQueryPage {
    pub table: String,
    pub rows_json: Vec<String>,
    pub next_cursor: Option<String>,
    pub access: String,
    pub examined: u64,
}

impl TryFrom<QueryPage> for TethysQueryPage {
    type Error = TethysError;

    fn try_from(page: QueryPage) -> Result<Self, Self::Error> {
        let mut rows_json = Vec::with_capacity(page.rows.len());
        for row in page.rows {
            let encoded =
                serde_json::to_string(row.raw_fields()).map_err(|err| TethysError::Transport {
                    message: format!("failed to serialize query row to JSON: {err}"),
                })?;
            rows_json.push(encoded);
        }
        Ok(Self {
            table: page.table,
            rows_json,
            next_cursor: page.next_cursor,
            access: page.access,
            examined: page.examined,
        })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Enum)]
pub enum TethysStepOutput {
    NamespaceCreated { namespace: String },
    NamespaceSelected { active_namespace: String },
    TableDefined { table: String },
    Inserted { table: String, primary_key: String },
    Mutated { table: String, updated: u64 },
    Removed { table: String, removed: u64 },
    Asserted { table: String, count: u64 },
    Projected { page: TethysQueryPage },
}

impl TryFrom<StepOutput> for TethysStepOutput {
    type Error = TethysError;

    fn try_from(output: StepOutput) -> Result<Self, Self::Error> {
        let converted = match output {
            StepOutput::NamespaceCreated { namespace } => Self::NamespaceCreated { namespace },
            StepOutput::NamespaceSelected { active_namespace } => {
                Self::NamespaceSelected { active_namespace }
            }
            StepOutput::TableDefined { table } => Self::TableDefined { table },
            StepOutput::Inserted { table, primary_key } => Self::Inserted { table, primary_key },
            StepOutput::Mutated { table, updated } => Self::Mutated { table, updated },
            StepOutput::Removed { table, removed } => Self::Removed { table, removed },
            StepOutput::Asserted { table, count } => Self::Asserted { table, count },
            StepOutput::Projected(page) => Self::Projected {
                page: TethysQueryPage::try_from(page)?,
            },
        };
        Ok(converted)
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysStepResult {
    pub step_index: u32,
    pub op: String,
    pub duration_us: u64,
    pub output: TethysStepOutput,
}

impl TryFrom<StepResult> for TethysStepResult {
    type Error = TethysError;

    fn try_from(step: StepResult) -> Result<Self, Self::Error> {
        Ok(Self {
            step_index: step.step_index,
            op: step.op,
            duration_us: step.duration_us,
            output: TethysStepOutput::try_from(step.output)?,
        })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysBatchResult {
    pub steps: Vec<TethysStepResult>,
}

impl TryFrom<BatchResult> for TethysBatchResult {
    type Error = TethysError;

    fn try_from(batch: BatchResult) -> Result<Self, Self::Error> {
        let steps = batch
            .steps
            .into_iter()
            .map(TethysStepResult::try_from)
            .collect::<Result<Vec<_>, _>>()?;
        Ok(Self { steps })
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysPoolHealth {
    pub name: String,
    pub queue_capacity: u64,
    pub in_flight: u64,
    pub completed_ops: u64,
    pub rejected_backpressure: u64,
    pub panics_caught: u64,
}

impl From<PoolHealth> for TethysPoolHealth {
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
pub struct TethysTroubleInfo {
    pub part: String,
    pub reason: String,
}

impl From<TroubleInfo> for TethysTroubleInfo {
    fn from(info: TroubleInfo) -> Self {
        Self {
            part: info.part,
            reason: info.reason,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysQuarantinedInfo {
    pub table: Option<String>,
    pub what: String,
    pub from: String,
    pub to: String,
    pub found: String,
}

impl From<QuarantinedInfo> for TethysQuarantinedInfo {
    fn from(info: QuarantinedInfo) -> Self {
        Self {
            table: info.table,
            what: info.what,
            from: info.from,
            to: info.to,
            found: info.found,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysEngineHealth {
    pub last_commit: u64,
    pub flushed_commit: u64,
    pub memory_limit_bytes: u64,
    pub table_memory_bytes: u64,
    pub cache_bytes: u64,
    pub cache_hits: u64,
    pub cache_misses: u64,
    pub files: Vec<u64>,
    pub file_bytes: u64,
    pub log_bytes: u64,
    pub log_groups: u64,
    pub log_commits: u64,
    pub log_records_damaged: u64,
    pub merges: u64,
    pub merged_bytes: u64,
}

impl From<EngineHealth> for TethysEngineHealth {
    fn from(engine: EngineHealth) -> Self {
        Self {
            last_commit: engine.last_commit,
            flushed_commit: engine.flushed_commit,
            memory_limit_bytes: engine.memory_limit_bytes,
            table_memory_bytes: engine.table_memory_bytes,
            cache_bytes: engine.cache_bytes,
            cache_hits: engine.cache_hits,
            cache_misses: engine.cache_misses,
            files: engine.files.into_iter().map(|n| n as u64).collect(),
            file_bytes: engine.file_bytes,
            log_bytes: engine.log_bytes,
            log_groups: engine.log_groups,
            log_commits: engine.log_commits,
            log_records_damaged: engine.log_records_damaged,
            merges: engine.merges,
            merged_bytes: engine.merged_bytes,
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysStoreHealth {
    pub namespaces: u64,
    pub tables: u64,
    pub total_rows: u64,
    pub writable: bool,
    pub troubles: Vec<TethysTroubleInfo>,
    pub quarantined: Vec<TethysQuarantinedInfo>,
    pub engine: TethysEngineHealth,
}

impl From<StoreHealth> for TethysStoreHealth {
    fn from(store: StoreHealth) -> Self {
        Self {
            namespaces: store.namespaces as u64,
            tables: store.tables as u64,
            total_rows: store.total_rows,
            writable: store.writable,
            troubles: store
                .troubles
                .into_iter()
                .map(TethysTroubleInfo::from)
                .collect(),
            quarantined: store
                .quarantined
                .into_iter()
                .map(TethysQuarantinedInfo::from)
                .collect(),
            engine: TethysEngineHealth::from(store.engine),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysReplicaHealth {
    pub id: String,
    pub confirmed_commit: u64,
    pub seen_ms_ago: u64,
}

impl From<ReplicaHealth> for TethysReplicaHealth {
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
pub struct TethysReplicationHealth {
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
    pub replicas: Vec<TethysReplicaHealth>,
}

impl From<ReplicationHealth> for TethysReplicationHealth {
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
                .map(TethysReplicaHealth::from)
                .collect(),
        }
    }
}

#[allow(unsafe_code)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, uniffi::Record)]
pub struct TethysServerHealth {
    pub pools: Vec<TethysPoolHealth>,
    pub store: Option<TethysStoreHealth>,
    pub replication: Option<TethysReplicationHealth>,
}

impl From<ServerHealth> for TethysServerHealth {
    fn from(health: ServerHealth) -> Self {
        Self {
            pools: health
                .pools
                .into_iter()
                .map(TethysPoolHealth::from)
                .collect(),
            store: health.store.map(TethysStoreHealth::from),
            replication: health.replication.map(TethysReplicationHealth::from),
        }
    }
}
