package tethys_test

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

	"github.com/SaturnCreations/Rhea-Tethys-SDK/go/tethys"
)

func strPtr(s string) *string { return &s }
func u32Ptr(v uint32) *uint32 { return &v }
func u64Ptr(v uint64) *uint64 { return &v }

func TestConnectConfigValidation(t *testing.T) {
	t.Run("missing CA fails with ErrConfig", func(t *testing.T) {
		_, err := tethys.Connect(tethys.Config{
			Addr:            "127.0.0.1:7421",
			ServerPubkeyHex: strings.Repeat("00", 32),
		})
		if err == nil {
			t.Fatal("expected config error when CA is missing")
		}
		if !errors.Is(err, tethys.ErrConfig) {
			t.Fatalf("expected ErrConfig, got: %v", err)
		}
	})

	t.Run("partial mTLS fails with ErrConfig", func(t *testing.T) {
		_, err := tethys.Connect(tethys.Config{
			Addr:            "127.0.0.1:7421",
			ServerPubkeyHex: strings.Repeat("00", 32),
			CaPem:           strPtr("pem"),
			MtlsCertPem:     strPtr("cert-only"),
		})
		if !errors.Is(err, tethys.ErrConfig) {
			t.Fatalf("expected ErrConfig, got: %v", err)
		}
	})
}

func TestClosedZeroClientIsSafe(t *testing.T) {
	var c tethys.Client
	if err := c.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := c.Ping(); !errors.Is(err, tethys.ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed on closed client, got: %v", err)
	}
}

func findTethysBinary() string {
	if p := os.Getenv("TETHYS_BIN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if dir := os.Getenv("CASSINI_SERVERS"); dir != "" {
		p := filepath.Join(dir, "tethys")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	candidates := []string{
		filepath.Join("..", "..", "..", "Tethys", "target", "release", "tethys"),
		filepath.Join("..", "..", "..", "Tethys", "target", "debug", "tethys"),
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

func TestIntegrationTethysTLS13AndTSL(t *testing.T) {
	bin := findTethysBinary()
	if bin == "" {
		t.Skip("tethys binary not found (set TETHYS_BIN or build ../Tethys in release mode)")
	}

	tmpDir := t.TempDir()
	certsDir := filepath.Join(tmpDir, "certs")
	dataDir := filepath.Join(tmpDir, "data")

	initOut, err := exec.Command(bin, "init-certs", "--out-dir", certsDir).CombinedOutput()
	if err != nil {
		t.Fatalf("tethys init-certs failed: %v\n%s", err, string(initOut))
	}
	var certs initCertsOutput
	if err := json.Unmarshal(initOut, &certs); err != nil {
		t.Fatalf("parse init-certs JSON: %v\n%s", err, string(initOut))
	}

	port := freePort(t)
	cfgPath := filepath.Join(tmpDir, "tethys.toml")
	cfgContent := fmt.Sprintf(`listen_addr = "127.0.0.1:%d"
data_dir = %q

[trusted_rhea_keys]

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
		filepath.Join(certsDir, "server.crt.pem"),
		filepath.Join(certsDir, "server.key.pem"),
		filepath.Join(certsDir, "ca.crt.pem"),
		filepath.Join(certsDir, "server_id.key.pem"),
		certs.ClientIdentityPubkey,
		certs.ClientIdentityPubkey,
	)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write tethys.toml: %v", err)
	}

	cmd := exec.Command(bin, "start", "--config", cfgPath)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start tethys server: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	clientCfg := tethys.Config{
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

	var client *tethys.Client
	deadline := time.Now().Add(10 * time.Second)
	for {
		var connErr error
		client, connErr = tethys.Connect(clientCfg)
		if connErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tethys did not become ready in time: %v\nstderr:\n%s", connErr, stderrBuf.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close failed: %v", err)
		}
	}()

	// 1. Ping, PoolStats, Health
	if _, err := client.Ping(); err != nil {
		t.Fatalf("Ping failed: %v", err)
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
		t.Fatal("expected non-empty pools in health snapshot")
	}

	// 2. Atomic batch DDL + DML
	batch, err := client.ExecuteBatch([]string{
		`create ns "app";`,
		`use ns "app";`,
		`define table "users" (id: U64 primary, name: String);`,
		`insert into "users" (id: U64 = 1u64, name: String = "Alice");`,
		`insert into "users" (id: U64 = 2u64, name: String = "Bob");`,
	})
	if err != nil {
		t.Fatalf("ExecuteBatch failed: %v", err)
	}
	if len(batch.Steps) != 5 {
		t.Fatalf("expected 5 batch steps, got %d", len(batch.Steps))
	}

	// 3. QueryTSL + JSON helpers
	page, err := client.QueryTSL(`project "app"::"users" |> limit(10);`)
	if err != nil {
		t.Fatalf("QueryTSL failed: %v", err)
	}
	if len(page.RowsJson) != 2 {
		t.Fatalf("expected 2 rows, got %d (%v)", len(page.RowsJson), page.RowsJson)
	}
	if !strings.Contains(page.RowsJson[0], "Alice") && !strings.Contains(page.RowsJson[1], "Alice") {
		t.Fatalf("expected Alice in rows: %v", page.RowsJson)
	}

	jsonRes, err := client.ExecuteJSON(`project "app"::"users" |> where(id: U64 == 2u64) |> limit(1);`)
	if err != nil {
		t.Fatalf("ExecuteJSON failed: %v", err)
	}
	if !strings.Contains(jsonRes, "Bob") {
		t.Fatalf("expected Bob in ExecuteJSON result: %s", jsonRes)
	}

	// 4. Dialect guard error surfaces as ErrDialect
	if _, err := client.QueryTSL(`project "app"::"users";`); !errors.Is(err, tethys.ErrDialect) {
		t.Fatalf("expected ErrDialect for unguarded project without limit, got: %v", err)
	}

	// 5. Clean idempotent Close()
	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if _, err := client.Ping(); !errors.Is(err, tethys.ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed after Close, got: %v", err)
	}
}
