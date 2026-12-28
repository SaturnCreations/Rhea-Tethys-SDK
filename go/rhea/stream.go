package rhea

import (
	"fmt"
	"sync"

	raw "github.com/SaturnCreations/Rhea-Tethys-SDK/go/internal/rhea_uniffi"
)

// UploadStream streams an artifact chunk-by-chunk into Rhea using constant O(chunk_size)
// memory across the cgo boundary and end-to-end BLAKE3 verification.
//
// Callers must either finish the upload via Finish or release resources via Close (for example,
// with defer stream.Close()). Both methods are safe to call multiple times.
type UploadStream struct {
	mu        sync.Mutex
	raw       *raw.RheaUploadStream
	chunkSize uint32
	closed    bool
}

func newUploadStream(handle *raw.RheaUploadStream) *UploadStream {
	return &UploadStream{
		raw:       handle,
		chunkSize: handle.ChunkSize(),
	}
}

// ChunkSize returns the negotiated maximum chunk size in bytes for this upload stream.
func (s *UploadStream) ChunkSize() uint32 {
	return s.chunkSize
}

// BytesSent returns the total payload bytes acknowledged by Rhea so far.
func (s *UploadStream) BytesSent() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.raw == nil {
		return 0
	}
	return s.raw.BytesSent()
}

// WriteChunk uploads data as one or more frame-sized chunks, verifying every server BLAKE3 ack.
func (s *UploadStream) WriteChunk(data []byte) ([]ChunkUploadAck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.raw == nil {
		return nil, fmt.Errorf("rhea: upload stream is closed: %w", ErrTransport)
	}
	return s.raw.WriteChunk(data)
}

// Finish seals the uploaded artifact on the server, verifies the content and manifest BLAKE3
// digests, and releases the underlying Rust stream handle immediately.
func (s *UploadStream) Finish() (UploadReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.raw == nil {
		return UploadReport{}, fmt.Errorf("rhea: upload stream is closed: %w", ErrTransport)
	}
	handle := s.raw
	s.raw = nil
	s.closed = true
	defer handle.Destroy()
	return handle.Finish()
}

// Close aborts an unfinished upload stream (releasing its leased connection) and destroys the
// underlying Rust FFI handle. Calling Close after Finish or calling it more than once is a no-op.
func (s *UploadStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.raw == nil {
		return nil
	}
	handle := s.raw
	s.raw = nil
	err := handle.Abort()
	handle.Destroy()
	return err
}

// DownloadStream streams verified artifact chunks from Rhea using constant O(chunk_size) memory
// across the cgo boundary.
//
// Always defer stream.Close() to release the Rust handle even if reading stops early.
type DownloadStream struct {
	mu       sync.Mutex
	raw      *raw.RheaDownloadStream
	manifest ManifestInfo
	closed   bool
}

func newDownloadStream(handle *raw.RheaDownloadStream) *DownloadStream {
	return &DownloadStream{
		raw:      handle,
		manifest: handle.Manifest(),
	}
}

// Manifest returns the locally verified manifest metadata for this artifact version.
func (s *DownloadStream) Manifest() ManifestInfo {
	return s.manifest
}

// NextChunk reads and BLAKE3-verifies the next chunk.
// When all chunks have been read and verified, NextChunk returns (nil, false, nil).
func (s *DownloadStream) NextChunk() ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.raw == nil {
		return nil, false, fmt.Errorf("rhea: download stream is closed: %w", ErrTransport)
	}
	chunk, err := s.raw.NextChunk()
	if err != nil {
		return nil, false, err
	}
	if chunk == nil {
		return nil, false, nil
	}
	return *chunk, true, nil
}

// Finish verifies completion after all chunks have been consumed and releases the underlying
// Rust FFI handle immediately.
func (s *DownloadStream) Finish() (DownloadReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.raw == nil {
		return DownloadReport{}, fmt.Errorf("rhea: download stream is closed: %w", ErrTransport)
	}
	handle := s.raw
	s.raw = nil
	s.closed = true
	defer handle.Destroy()
	return handle.Finish()
}

// Close releases the underlying Rust stream state and destroys the FFI handle immediately.
// Calling Close after Finish or calling it more than once is a no-op.
func (s *DownloadStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.raw == nil {
		return nil
	}
	handle := s.raw
	s.raw = nil
	err := handle.Close()
	handle.Destroy()
	return err
}
