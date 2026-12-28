package tethys

import (
	raw "github.com/SaturnCreations/Rhea-Tethys-SDK/go/internal/tethys_uniffi"
)

// Configuration and response types re-exported from the generated UniFFI bindings.
type (
	Config            = raw.TethysConfig
	Endpoint          = raw.TethysEndpoint
	PoolStats         = raw.TethysPoolStats
	QueryPage         = raw.TethysQueryPage
	StepOutput        = raw.TethysStepOutput
	StepResult        = raw.TethysStepResult
	BatchResult       = raw.TethysBatchResult
	PoolHealth        = raw.TethysPoolHealth
	TroubleInfo       = raw.TethysTroubleInfo
	QuarantinedInfo   = raw.TethysQuarantinedInfo
	EngineHealth      = raw.TethysEngineHealth
	StoreHealth       = raw.TethysStoreHealth
	ReplicaHealth     = raw.TethysReplicaHealth
	ReplicationHealth = raw.TethysReplicationHealth
	ServerHealth      = raw.TethysServerHealth
	ErrorLocation     = raw.TethysErrorLocation
	Error             = raw.TethysError
)

// Concrete StepOutput variants returned in BatchResult steps.
type (
	StepOutputNamespaceCreated  = raw.TethysStepOutputNamespaceCreated
	StepOutputNamespaceSelected = raw.TethysStepOutputNamespaceSelected
	StepOutputTableDefined      = raw.TethysStepOutputTableDefined
	StepOutputInserted          = raw.TethysStepOutputInserted
	StepOutputMutated           = raw.TethysStepOutputMutated
	StepOutputRemoved           = raw.TethysStepOutputRemoved
	StepOutputAsserted          = raw.TethysStepOutputAsserted
	StepOutputProjected         = raw.TethysStepOutputProjected
)

// Typed Tethys error variants usable with errors.As.
type (
	ConfigError     = raw.TethysErrorConfig
	TransportError  = raw.TethysErrorTransport
	TLSError        = raw.TethysErrorTls
	AuthError       = raw.TethysErrorAuth
	TimeoutError    = raw.TethysErrorTimeout
	DialectError    = raw.TethysErrorDialect
	IntegrityError  = raw.TethysErrorIntegrity
	ServerError     = raw.TethysErrorServer
	PoolClosedError = raw.TethysErrorPoolClosed
	RuntimeError    = raw.TethysErrorRuntime
)

// Sentinel errors usable with errors.Is.
var (
	ErrConfig     = raw.ErrTethysErrorConfig
	ErrTransport  = raw.ErrTethysErrorTransport
	ErrTLS        = raw.ErrTethysErrorTls
	ErrAuth       = raw.ErrTethysErrorAuth
	ErrTimeout    = raw.ErrTethysErrorTimeout
	ErrDialect    = raw.ErrTethysErrorDialect
	ErrIntegrity  = raw.ErrTethysErrorIntegrity
	ErrServer     = raw.ErrTethysErrorServer
	ErrPoolClosed = raw.ErrTethysErrorPoolClosed
	ErrRuntime    = raw.ErrTethysErrorRuntime
)
