// Package tethys provides an idiomatic Go client for Tethys over RTBP v1 (TCP + TLS 1.3),
// backed by the official Rust tethys-client crate through UniFFI and cgo.
package tethys

import (
	"sync"
	"time"

	raw "github.com/SaturnCreations/Rhea-Tethys-SDK/go/internal/tethys_uniffi"
)

// Client is a thread-safe, pooled client for Tethys over mandatory TLS 1.3.
//
// Always call Close when done to gracefully drain the Rust connection pool, stop the background
// heartbeat task, and immediately release the underlying FFI handle.
type Client struct {
	mu     sync.RWMutex
	raw    *raw.TethysClient
	closed bool
}

// Connect connects to the configured Tethys server(s), warms up the internal connection pool,
// and starts automatic heartbeats.
func Connect(cfg Config) (*Client, error) {
	handle, err := raw.TethysClientConnect(cfg)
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

func (c *Client) handleLocked() (*raw.TethysClient, error) {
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

// Execute parses, validates locally, and atomically executes a TSL script.
func (c *Client) Execute(tsl string) (BatchResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return BatchResult{}, err
	}
	return h.Execute(tsl)
}

// ExecuteJSON executes a TSL script and returns the structured batch result serialized as JSON.
func (c *Client) ExecuteJSON(tsl string) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return "", err
	}
	return h.ExecuteJson(tsl)
}

// ExecuteBatch parses and atomically executes multiple TSL statements in written order as one transaction.
func (c *Client) ExecuteBatch(statements []string) (BatchResult, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return BatchResult{}, err
	}
	return h.ExecuteBatch(statements)
}

// ExecuteBatchJSON executes multiple TSL statements atomically and returns the result serialized as JSON.
func (c *Client) ExecuteBatchJSON(statements []string) (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return "", err
	}
	return h.ExecuteBatchJson(statements)
}

// QueryTSL executes a TSL script containing a `project` statement and returns its paginated rows.
func (c *Client) QueryTSL(tsl string) (QueryPage, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	h, err := c.handleLocked()
	if err != nil {
		return QueryPage{}, err
	}
	return h.QueryTsl(tsl)
}
