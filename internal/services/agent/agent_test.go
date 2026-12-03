package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hann0w0/singbox-panel/internal/domain/protocol"
)

func TestOnCommandRejectsInvalidPayload(t *testing.T) {
	a := &Agent{}
	res := a.onCommand(context.Background(), protocol.Envelope{
		Type:    protocol.CmdTestOutbound,
		ID:      "bad-payload",
		Payload: []byte(`{"host":`),
	})
	if res.OK || !strings.Contains(res.Error, "decode command payload") {
		t.Fatalf("result = %+v", res)
	}
}

func TestEveryCommandHasABoundedTimeout(t *testing.T) {
	for _, command := range []protocol.MessageType{
		protocol.CmdInstallSingbox,
		protocol.CmdApplyConfig,
		protocol.CmdServiceAction,
		protocol.CmdGetStatus,
		protocol.CmdGetConfig,
		protocol.CmdUpdateAgent,
		protocol.CmdTestOutbound,
		protocol.CmdGetLogs,
		protocol.CmdStreamLogs,
		protocol.CmdUninstallSingbox,
		protocol.CmdUninstallAgent,
	} {
		if timeout := commandTimeout(command); timeout <= 0 {
			t.Fatalf("command %s timeout = %s", command, timeout)
		}
	}
}

func TestCmdGetConfigReturnsStructuredErrorWhenEnvelopeExceedsPayloadLimit(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	srcPath := filepath.Join(dir, "config.json.source")

	// Build a valid JSON config whose raw byte size (~10 MiB) is well below both
	// maxConfigSize (16 MiB) and MaxEnvelopePayloadSize (15 MiB), but whose
	// JSON-escaped ConfigData.Raw inside CommandResultEvt exceeds 15 MiB because
	// every quote/newline expands when serialized as a JSON string.
	var buf bytes.Buffer
	buf.WriteString(`{"inbounds":[`)
	for i := 0; buf.Len() < 10<<20; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString("\n{\"tag\":\"in\",\"type\":\"mixed\",\"listen_port\":1080}")
	}
	buf.WriteString("\n]}")
	if buf.Len() >= protocol.MaxEnvelopePayloadSize {
		t.Fatalf("expected raw config < %d bytes, got %d", protocol.MaxEnvelopePayloadSize, buf.Len())
	}
	if err := os.WriteFile(cfgPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	origCfg, origSrc := getConfigPath, getConfigSourcePath
	getConfigPath, getConfigSourcePath = cfgPath, srcPath
	t.Cleanup(func() {
		getConfigPath, getConfigSourcePath = origCfg, origSrc
	})

	a := &Agent{}
	res := a.onCommand(context.Background(), protocol.Envelope{
		Type: protocol.CmdGetConfig,
		ID:   "oversized-config",
	})
	if res.OK {
		t.Fatalf("expected structured failure for oversized config response, got OK=true with %d bytes of data", len(res.Data))
	}
	if len(res.Data) != 0 {
		t.Fatalf("expected empty Data on error, got %d bytes", len(res.Data))
	}
	if !strings.Contains(res.Error, "exceeds") {
		t.Fatalf("unexpected error: %q", res.Error)
	}
	env, err := protocol.NewEnvelope(protocol.EvtCommandResult, res.ID, res)
	if err != nil {
		t.Fatalf("marshal error envelope: %v", err)
	}
	if len(env.Payload) > protocol.MaxEnvelopePayloadSize {
		t.Fatalf("error envelope payload too large: %d", len(env.Payload))
	}
}

func TestCmdGetConfigReturnsStructuredErrorWhenFileExceedsMaxConfigSize(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	srcPath := filepath.Join(dir, "config.json.source")

	oversized := bytes.Repeat([]byte("a"), maxConfigSize+1)
	if err := os.WriteFile(cfgPath, oversized, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	res := buildGetConfigResult("too-big-file", cfgPath, srcPath, protocol.MaxEnvelopePayloadSize, protocol.MaxEnvelopeMessageSize)
	if res.OK {
		t.Fatalf("expected error for >maxConfigSize file, got OK=true")
	}
	if !strings.Contains(res.Error, "exceeds") {
		t.Fatalf("unexpected error: %q", res.Error)
	}
}

func TestCmdGetConfigNormalAndMissing(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	srcPath := filepath.Join(dir, "config.json.source")

	missing := buildGetConfigResult("missing", cfgPath, srcPath, protocol.MaxEnvelopePayloadSize, protocol.MaxEnvelopeMessageSize)
	if !missing.OK {
		t.Fatalf("missing config should succeed with exists=false, got %+v", missing)
	}
	var missingData protocol.ConfigData
	if err := json.Unmarshal(missing.Data, &missingData); err != nil {
		t.Fatalf("unmarshal missing config data: %v", err)
	}
	if missingData.Exists || missingData.Raw != "" {
		t.Fatalf("expected exists=false empty raw, got %+v", missingData)
	}

	raw := `{"inbounds":[{"tag":"vless-in","type":"vless","listen_port":443}]}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	okRes := buildGetConfigResult("present", cfgPath, srcPath, protocol.MaxEnvelopePayloadSize, protocol.MaxEnvelopeMessageSize)
	if !okRes.OK {
		t.Fatalf("present config failed: %+v", okRes)
	}
	var okData protocol.ConfigData
	if err := json.Unmarshal(okRes.Data, &okData); err != nil {
		t.Fatalf("unmarshal config data: %v", err)
	}
	if !okData.Exists || okData.Raw != raw || len(okData.Inbounds) != 1 || okData.Inbounds[0].Tag != "vless-in" {
		t.Fatalf("unexpected config data: %+v", okData)
	}
}
