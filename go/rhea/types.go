package rhea

import (
	raw "github.com/SaturnCreations/Rhea-Tethys-SDK/go/internal/rhea_uniffi"
)

// Configuration and response types re-exported from the generated UniFFI bindings.
type (
	Config              = raw.RheaConfig
	Endpoint            = raw.RheaEndpoint
	PoolStats           = raw.RheaPoolStats
	StepResult          = raw.RheaStepResult
	BatchResult         = raw.RheaBatchResult
	ManifestInfo        = raw.RheaManifestInfo
	FindPage            = raw.RheaFindPage
	GcSweepReport       = raw.RheaGcSweepReport
	UploadOptions       = raw.RheaUploadOptions
	ChunkUploadAck      = raw.RheaChunkUploadAck
	UploadReport        = raw.RheaUploadReport
	DownloadOptions     = raw.RheaDownloadOptions
	DownloadReport      = raw.RheaDownloadReport
	DownloadBytesResult = raw.RheaDownloadBytesResult
	PoolHealth          = raw.RheaPoolHealth
	DamagedChunkInfo    = raw.RheaDamagedChunkInfo
	ReadOnlyPartInfo    = raw.RheaReadOnlyPartInfo
	StoreHealth         = raw.RheaStoreHealth
	ReplicaHealth       = raw.RheaReplicaHealth
	ReplicationHealth   = raw.RheaReplicationHealth
	ServerHealth        = raw.RheaServerHealth
	ErrorLocation       = raw.RheaErrorLocation
	Error               = raw.RheaError
)

// Typed Rhea error variants usable with errors.As.
type (
	ConfigError     = raw.RheaErrorConfig
	TransportError  = raw.RheaErrorTransport
	TLSError        = raw.RheaErrorTls
	AuthError       = raw.RheaErrorAuth
	TimeoutError    = raw.RheaErrorTimeout
	DialectError    = raw.RheaErrorDialect
	IntegrityError  = raw.RheaErrorIntegrity
	ServerError     = raw.RheaErrorServer
	PoolClosedError = raw.RheaErrorPoolClosed
	IOError         = raw.RheaErrorIo
	RuntimeError    = raw.RheaErrorRuntime
)

// Sentinel errors usable with errors.Is.
var (
	ErrConfig     = raw.ErrRheaErrorConfig
	ErrTransport  = raw.ErrRheaErrorTransport
	ErrTLS        = raw.ErrRheaErrorTls
	ErrAuth       = raw.ErrRheaErrorAuth
	ErrTimeout    = raw.ErrRheaErrorTimeout
	ErrDialect    = raw.ErrRheaErrorDialect
	ErrIntegrity  = raw.ErrRheaErrorIntegrity
	ErrServer     = raw.ErrRheaErrorServer
	ErrPoolClosed = raw.ErrRheaErrorPoolClosed
	ErrIO         = raw.ErrRheaErrorIo
	ErrRuntime    = raw.ErrRheaErrorRuntime
)
