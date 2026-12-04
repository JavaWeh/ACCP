//go:build integration

package controlplane

import (
	"testing"
)

// TestLiveHandshakeResponseMatchesAdapterSchema verifies the real HTTP
// POST /api/v1/adapters/handshake response validates against
// adapter.schema.json#/$defs/HandshakeResponse so server and schema cannot
// drift apart silently.
func TestLiveHandshakeResponseMatchesAdapterSchema(t *testing.T) {
	f := setupExecution(t)
	responseSchema := compileAdapterSchema(t, "HandshakeResponse")
	body := f.expect(f.call(f.token, "POST", "/adapters/handshake", newID("key"), "", Object{"manifest": f.manifest}), 200, "M2HandshakeResponse")
	if err := responseSchema.Validate(body); err != nil {
		t.Fatalf("live /adapters/handshake response failed adapter.schema.json#/$defs/HandshakeResponse: %v", err)
	}
}
