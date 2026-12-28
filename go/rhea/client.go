// Package rhea provides an idiomatic Go client for Rhea Object Storage over RTBP v1 (TCP + TLS 1.3),
// backed by the official Rust rhea-client crate through UniFFI and cgo.
package rhea

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	raw "github.com/SaturnCreations/Rhea-Tethys-SDK/go/internal/rhea_uniffi"
)

const defaultStreamChunkSize = 1024 * 1024

// Client is a thread-safe, pooled client for Rhea over mandatory TLS 1.3.
//
// Always call Close when done to gracefully drain the Rust connection pool, stop the background
// heartbeat task, and immediately release the underlying FFI handle.
type Client struct {
	mu     sync.RWMutex
	raw    *raw.RheaClient
	closed bool
}

// Connect connects to the configured Rhea server(s), warms up the internal connection pool,
// and starts automatic heartbeats.
func Connect(cfg Config) (*Client, error) {
	handle, err := raw.RheaClientConnect(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{raw: handle}, nil
}

// Close gracefully closes idle connections, stops the background heartbeat task, and immediately
// releases the underlying Rust FFI handle. Close is idempotent and safe to call concurrently.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.raw == nil {
		return nil
	}
	handle := c.raw
	c.raw = nil
	err := handle.Close()
	handle.Destroy()
	return err
}

func (c *Client) handleLocked() (*raw.RheaClient, error) {
	if c.closed || c.raw == nil {
		return nil, ErrPoolClosed
	}
	return c.raw, nil
}

// PoolStats returns a snapshot of live and idle connection counts.
func (c *Client) PoolStats() (PoolStats, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return PoolStats{}, err
	}
	return h.PoolStats(), nil
}

// PingUs sends a heartbeat ping and returns the round-trip latency in microseconds.
func (c *Client) PingUs() (uint64, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return 0, err
	}
	return h.PingUs()
}

// Ping sends a heartbeat ping and returns the round-trip latency as a time.Duration.
func (c *Client) Ping() (time.Duration, error) {
	us, err := c.PingUs()
	if err != nil {
		return 0, err
	}
	return time.Duration(us) * time.Microsecond, nil
}

// Health fetches the server runtime, storage, and replication health snapshot.
func (c *Client) Health() (ServerHealth, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return ServerHealth{}, err
	}
	return h.Health()
}

// Execute parses, type-checks locally, and executes an RSL script strictly in written order.
func (c *Client) Execute(rsl string) (BatchResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return BatchResult{}, err
	}
	return h.Execute(rsl)
}

// ExecuteJSON executes an RSL script and returns the structured batch result serialized as JSON.
func (c *Client) ExecuteJSON(rsl string) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return "", err
	}
	return h.ExecuteJson(rsl)
}

// FindRSL executes an RSL script containing a `find` statement and returns a paginated result.
func (c *Client) FindRSL(rsl string) (FindPage, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return FindPage{}, err
	}
	return h.FindRsl(rsl)
}

// ReadManifest reads an artifact manifest and verifies its RHEA-MANIFEST-V1 BLAKE3 digest locally.
func (c *Client) ReadManifest(artifactID string, version uint64) (ManifestInfo, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return ManifestInfo{}, err
	}
	return h.ReadManifest(artifactID, version)
}

// VerifyManifest asks the server to verify the stored chunks and manifest digest of an artifact version.
func (c *Client) VerifyManifest(artifactID string, version uint64) (bool, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return false, err
	}
	return h.VerifyManifest(artifactID, version)
}

// TagArtifact attaches or updates a metadata tag on an artifact version.
func (c *Client) TagArtifact(artifactID string, version uint64, key, value string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return err
	}
	return h.TagArtifact(artifactID, version, key, value)
}

// UntagArtifact removes a metadata tag from an artifact version.
func (c *Client) UntagArtifact(artifactID string, version uint64, key string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return err
	}
	return h.UntagArtifact(artifactID, version, key)
}

// PinArtifact adds a retention pin label to an artifact version.
func (c *Client) PinArtifact(artifactID string, version uint64, label string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return err
	}
	return h.PinArtifact(artifactID, version, label)
}

// UnpinArtifact removes a retention pin label from an artifact version.
func (c *Client) UnpinArtifact(artifactID string, version uint64, label string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return err
	}
	return h.UnpinArtifact(artifactID, version, label)
}

// IssueRef requests a signed ArtifactRefV1 token for the given artifact version.
func (c *Client) IssueRef(artifactID string, version, ttlMs uint64) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return "", err
	}
	return h.IssueRef(artifactID, version, ttlMs)
}

// DeleteVersion soft-deletes a specific artifact version.
func (c *Client) DeleteVersion(artifactID string, version uint64) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return err
	}
	return h.DeleteVersion(artifactID, version)
}

// GCSweep triggers garbage collection (or a dry-run) of unreferenced chunks on the server.
func (c *Client) GCSweep(dryRun bool) (GcSweepReport, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return GcSweepReport{}, err
	}
	return h.GcSweep(dryRun)
}

// UploadBytes uploads a small artifact from an in-memory byte slice.
// For large files, prefer UploadFile (zero-copy disk streaming in Rust) or UploadReader.
func (c *Client) UploadBytes(artifactID, mediaType string, data []byte, opts *UploadOptions) (UploadReport, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return UploadReport{}, err
	}
	return h.UploadBytes(artifactID, mediaType, data, opts)
}

// DownloadBytes downloads a small artifact into memory with chunk, manifest, and content BLAKE3 checks.
// For large files, prefer DownloadFile (zero-copy disk streaming in Rust) or DownloadWriter.
func (c *Client) DownloadBytes(artifactID string, version uint64, opts *DownloadOptions) (DownloadBytesResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return DownloadBytesResult{}, err
	}
	return h.DownloadBytes(artifactID, version, opts)
}

// UploadFile streams an artifact directly from disk inside Rust using constant O(chunk_size)
// memory and end-to-end BLAKE3 verification, without copying file payloads across cgo.
func (c *Client) UploadFile(artifactID, mediaType, path string, opts *UploadOptions) (UploadReport, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return UploadReport{}, err
	}
	return h.UploadFile(artifactID, mediaType, path, opts)
}

// DownloadFile streams an artifact directly to disk inside Rust using constant O(chunk_size)
// memory and end-to-end BLAKE3 verification, without copying file payloads across cgo.
func (c *Client) DownloadFile(artifactID string, version uint64, path string, opts *DownloadOptions) (DownloadReport, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return DownloadReport{}, err
	}
	return h.DownloadFile(artifactID, version, path, opts)
}

// OpenUpload opens an incremental chunk-by-chunk upload stream.
func (c *Client) OpenUpload(artifactID, mediaType string, opts *UploadOptions) (*UploadStream, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return nil, err
	}
	stream, err := h.OpenUpload(artifactID, mediaType, opts)
	if err != nil {
		return nil, err
	}
	return newUploadStream(stream), nil
}

// OpenDownload opens an incremental chunk-by-chunk download stream.
func (c *Client) OpenDownload(artifactID string, version uint64, opts *DownloadOptions) (*DownloadStream, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return nil, err
	}
	stream, err := h.OpenDownload(artifactID, version, opts)
	if err != nil {
		return nil, err
	}
	return newDownloadStream(stream), nil
}

// UploadReader streams all bytes from r into Rhea using a single fixed-size chunk buffer
// (O(chunk_size) memory across cgo) with per-chunk and sealed-manifest BLAKE3 verification.
func (c *Client) UploadReader(artifactID, mediaType string, r io.Reader, opts *UploadOptions) (UploadReport, error) {
	if r == nil {
		return UploadReport{}, fmt.Errorf("rhea: upload reader must not be nil: %w", ErrConfig)
	}
	stream, err := c.OpenUpload(artifactID, mediaType, opts)
	if err != nil {
		return UploadReport{}, err
	}
	defer func() { _ = stream.Close() }()

	chunkSize := int(stream.ChunkSize())
	if chunkSize <= 0 {
		chunkSize = defaultStreamChunkSize
	}
	buf := make([]byte, chunkSize)

	for {
		n, readErr := io.ReadFull(r, buf)
		if n > 0 {
			if _, err := stream.WriteChunk(buf[:n]); err != nil {
				return UploadReport{}, err
			}
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return UploadReport{}, readErr
		}
	}
	return stream.Finish()
}

// DownloadWriter streams verified chunks from Rhea into w using constant O(chunk_size) memory
// across cgo, verifying every range, chunk, manifest, and full content via BLAKE3.
func (c *Client) DownloadWriter(artifactID string, version uint64, w io.Writer, opts *DownloadOptions) (DownloadReport, error) {
	if w == nil {
		return DownloadReport{}, fmt.Errorf("rhea: download writer must not be nil: %w", ErrConfig)
	}
	stream, err := c.OpenDownload(artifactID, version, opts)
	if err != nil {
		return DownloadReport{}, err
	}
	defer func() { _ = stream.Close() }()

	for {
		chunk, ok, err := stream.NextChunk()
		if err != nil {
			return DownloadReport{}, err
		}
		if !ok {
			break
		}
		if len(chunk) > 0 {
			if _, err := w.Write(chunk); err != nil {
				return DownloadReport{}, err
			}
		}
	}
	return stream.Finish()
}
