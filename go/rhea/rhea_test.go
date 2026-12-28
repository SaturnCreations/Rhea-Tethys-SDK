package rhea_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SaturnCreations/Rhea-Tethys-SDK/go/rhea"
)

func strPtr(s string) *string { return &s }
func u32Ptr(v uint32) *uint32 { return &v }
func u64Ptr(v uint64) *uint64 { return &v }

func TestConnectConfigValidation(t *testing.T) {
	t.Run("missing CA fails with ErrConfig", func(t *testing.T) {
		_, err := rhea.Connect(rhea.Config{
			Addr:            "127.0.0.1:7420",
			ServerPubkeyHex: strings.Repeat("00", 32),
		})
		if err == nil {
			t.Fatal("expected config error when CA is missing")
		}
		if !errors.Is(err, rhea.ErrConfig) {
			t.Fatalf("expected ErrConfig, got: %v", err)
		}
	})

	t.Run("both CA sources fails with ErrConfig", func(t *testing.T) {
		_, err := rhea.Connect(rhea.Config{
			Addr:            "127.0.0.1:7420",
			ServerPubkeyHex: strings.Repeat("00", 32),
			CaPem:           strPtr("pem"),
			CaPemFile:       strPtr("/tmp/ca.pem"),
		})
		if !errors.Is(err, rhea.ErrConfig) {
			t.Fatalf("expected ErrConfig, got: %v", err)
		}
	})

	t.Run("invalid server pubkey fails with ErrConfig", func(t *testing.T) {
		_, err := rhea.Connect(rhea.Config{
			Addr:            "127.0.0.1:7420",
			ServerPubkeyHex: "not-hex",
			CaPem:           strPtr("pem"),
		})
		if !errors.Is(err, rhea.ErrConfig) {
			t.Fatalf("expected ErrConfig, got: %v", err)
		}
	})
}

func TestClosedZeroClientIsSafe(t *testing.T) {
	var c rhea.Client
	if err := c.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := c.Ping(); !errors.Is(err, rhea.ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed on closed client, got: %v", err)
	}
	if _, err := c.UploadReader("a", "text/plain", nil, nil); !errors.Is(err, rhea.ErrConfig) {
		t.Fatalf("expected ErrConfig on nil reader, got: %v", err)
	}
	if _, err := c.DownloadWriter("a", 1, nil, nil); !errors.Is(err, rhea.ErrConfig) {
		t.Fatalf("expected ErrConfig on nil writer, got: %v", err)
	}
}

func findRheaBinary() string {
	if p := os.Getenv("RHEA_BIN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if dir := os.Getenv("CASSINI_SERVERS"); dir != "" {
		p := filepath.Join(dir, "rhea")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	candidates := []string{
		filepath.Join("..", "..", "..", "Rhea", "target", "release", "rhea"),
		filepath.Join("..", "..", "..", "Rhea", "target", "debug", "rhea"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			abs, err := filepath.Abs(p)
			if err == nil {
				return abs
			}
			return p
		}
	}
	return ""
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

type initCertsOutput struct {
	ServerIdentityPubkey string `json:"server_identity_pubkey"`
	ClientIdentityPubkey string `json:"client_identity_pubkey"`
}

func TestIntegrationRheaTLS13AndStreaming(t *testing.T) {
	bin := findRheaBinary()
	if bin == "" {
		t.Skip("rhea binary not found (set RHEA_BIN or build ../Rhea in release mode)")
	}

	tmpDir := t.TempDir()
	certsDir := filepath.Join(tmpDir, "certs")
	dataDir := filepath.Join(tmpDir, "data")

	initOut, err := exec.Command(bin, "init-certs", "--out-dir", certsDir).CombinedOutput()
	if err != nil {
		t.Fatalf("rhea init-certs failed: %v\n%s", err, string(initOut))
	}
	var certs initCertsOutput
	if err := json.Unmarshal(initOut, &certs); err != nil {
		t.Fatalf("parse init-certs JSON: %v\n%s", err, string(initOut))
	}

	port := freePort(t)
	cfgPath := filepath.Join(tmpDir, "rhea.toml")
	cfgContent := fmt.Sprintf(`listen_addr = "127.0.0.1:%d"
data_dir = %q
cluster_id = "rhea-go-test"
issuer_key_id = "rhea-go-key-1"
signing_key_pem = %q

[tls]
cert_pem = %q
key_pem = %q
ca_pem = %q
require_client_cert = true

[auth]
server_identity_key_pem = %q
allowed_client_pubkeys_hex = [%q]
admin_pubkeys_hex = [%q]
`,
		port,
		dataDir,
		filepath.Join(certsDir, "artifact_signing.key.pem"),
		filepath.Join(certsDir, "server.crt.pem"),
		filepath.Join(certsDir, "server.key.pem"),
		filepath.Join(certsDir, "ca.crt.pem"),
		filepath.Join(certsDir, "server_id.key.pem"),
		certs.ClientIdentityPubkey,
		certs.ClientIdentityPubkey,
	)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write rhea.toml: %v", err)
	}

	cmd := exec.Command(bin, "start", "--config", cfgPath)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start rhea server: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	clientCfg := rhea.Config{
		Addr:               fmt.Sprintf("127.0.0.1:%d", port),
		ServerPubkeyHex:    certs.ServerIdentityPubkey,
		ServerName:         strPtr("localhost"),
		CaPemFile:          strPtr(filepath.Join(certsDir, "ca.crt.pem")),
		MtlsCertFile:       strPtr(filepath.Join(certsDir, "client.crt.pem")),
		MtlsKeyFile:        strPtr(filepath.Join(certsDir, "client.key.pem")),
		IdentityPemFile:    strPtr(filepath.Join(certsDir, "client_id.key.pem")),
		ConnectTimeoutMs:   u64Ptr(2000),
		OperationTimeoutMs: u64Ptr(5000),
		MinConnections:     u32Ptr(1),
		MaxConnections:     u32Ptr(4),
	}

	var client *rhea.Client
	deadline := time.Now().Add(10 * time.Second)
	for {
		var connErr error
		client, connErr = rhea.Connect(clientCfg)
		if connErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rhea did not become ready in time: %v\nstderr:\n%s", connErr, stderrBuf.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close failed: %v", err)
		}
	}()

	// 1. Ping, PoolStats, Health
	if latency, err := client.Ping(); err != nil {
		t.Fatalf("Ping failed: %v", err)
	} else if latency < 0 {
		t.Fatalf("unexpected negative latency: %v", latency)
	}
	stats, err := client.PoolStats()
	if err != nil {
		t.Fatalf("PoolStats failed: %v", err)
	}
	if stats.MaxConnections != 4 {
		t.Fatalf("expected MaxConnections=4, got %d", stats.MaxConnections)
	}
	health, err := client.Health()
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if len(health.Pools) == 0 {
		t.Fatal("expected non-empty server pools in health snapshot")
	}

	// 2. Small bytes upload/download + manifest + tags/pins/ref
	smallPayload := []byte("hello from Go UniFFI SDK over TLS 1.3!")
	upSmall, err := client.UploadBytes("go/hello.txt", "text/plain", smallPayload, nil)
	if err != nil {
		t.Fatalf("UploadBytes failed: %v", err)
	}
	dlSmall, err := client.DownloadBytes(upSmall.ArtifactId, upSmall.Version, nil)
	if err != nil {
		t.Fatalf("DownloadBytes failed: %v", err)
	}
	if !bytes.Equal(dlSmall.Data, smallPayload) {
		t.Fatalf("downloaded bytes mismatch: got %q", dlSmall.Data)
	}
	if dlSmall.Report.ContentBlake3Hex != upSmall.ContentBlake3Hex {
		t.Fatalf("BLAKE3 mismatch: upload=%s download=%s", upSmall.ContentBlake3Hex, dlSmall.Report.ContentBlake3Hex)
	}
	ok, err := client.VerifyManifest(upSmall.ArtifactId, upSmall.Version)
	if err != nil || !ok {
		t.Fatalf("VerifyManifest failed: ok=%v err=%v", ok, err)
	}
	if err := client.TagArtifact(upSmall.ArtifactId, upSmall.Version, "env", "test"); err != nil {
		t.Fatalf("TagArtifact failed: %v", err)
	}
	refToken, err := client.IssueRef(upSmall.ArtifactId, upSmall.Version, 60_000)
	if err != nil || refToken == "" {
		t.Fatalf("IssueRef failed: token=%q err=%v", refToken, err)
	}

	// 3. Large file streaming by path (zero payload bytes crossing cgo)
	largeSize := 2*1024*1024 + 131_077 // ~2.12 MiB across multiple chunks
	largeData := make([]byte, largeSize)
	for i := range largeData {
		largeData[i] = byte((i*31 + 17) & 0xff)
	}
	srcPath := filepath.Join(tmpDir, "source.bin")
	dstPath := filepath.Join(tmpDir, "downloaded.bin")
	if err := os.WriteFile(srcPath, largeData, 0o600); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	upFile, err := client.UploadFile("go/large-file.bin", "application/octet-stream", srcPath, &rhea.UploadOptions{
		ChunkSize: u32Ptr(512 * 1024),
	})
	if err != nil {
		t.Fatalf("UploadFile failed: %v", err)
	}
	if upFile.TotalBytes != uint64(largeSize) || upFile.ChunkCount < 5 {
		t.Fatalf("unexpected UploadFile report: %+v", upFile)
	}
	dlFile, err := client.DownloadFile(upFile.ArtifactId, upFile.Version, dstPath, &rhea.DownloadOptions{
		ExpectedContentBlake3Hex:  strPtr(upFile.ContentBlake3Hex),
		ExpectedManifestBlake3Hex: strPtr(upFile.ManifestBlake3Hex),
	})
	if err != nil {
		t.Fatalf("DownloadFile failed: %v", err)
	}
	if dlFile.TotalBytes != uint64(largeSize) {
		t.Fatalf("unexpected DownloadFile bytes: %d", dlFile.TotalBytes)
	}
	gotFileBytes, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(gotFileBytes, largeData) {
		t.Fatal("downloaded file content does not match source file")
	}

	// 4. Chunked io.Reader / io.Writer streaming (constant memory across cgo)
	upStream, err := client.UploadReader(
		"go/streamed.bin",
		"application/octet-stream",
		bytes.NewReader(largeData),
		&rhea.UploadOptions{ChunkSize: u32Ptr(256 * 1024)},
	)
	if err != nil {
		t.Fatalf("UploadReader failed: %v", err)
	}
	if upStream.ContentBlake3Hex != upFile.ContentBlake3Hex {
		t.Fatalf("streamed content BLAKE3 mismatch: %s vs %s", upStream.ContentBlake3Hex, upFile.ContentBlake3Hex)
	}
	var outBuf bytes.Buffer
	dlStream, err := client.DownloadWriter(upStream.ArtifactId, upStream.Version, &outBuf, &rhea.DownloadOptions{
		ExpectedContentBlake3Hex: strPtr(upStream.ContentBlake3Hex),
	})
	if err != nil {
		t.Fatalf("DownloadWriter failed: %v", err)
	}
	if dlStream.TotalBytes != uint64(largeSize) || !bytes.Equal(outBuf.Bytes(), largeData) {
		t.Fatal("DownloadWriter content mismatch")
	}

	// 5. Clean idempotent Close() releases pool & FFI handle
	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := client.Ping(); !errors.Is(err, rhea.ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed after Close, got: %v", err)
	}
}
