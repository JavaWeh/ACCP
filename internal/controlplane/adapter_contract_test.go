package controlplane

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/JavaWeh/ACCP/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compileAdapterSchema(t *testing.T, def string) *jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	entries, err := contracts.Schemas.ReadDir("schemas")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := contracts.Schemas.ReadFile("schemas/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err = json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if err = compiler.AddResource(doc["$id"].(string), doc); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := compiler.Compile("https://accp.example/schemas/v0.1/adapter.schema.json#/$defs/" + def)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// TestAdapterSchemaMatchesRuntimeContract guards against drift between
// contracts/schemas/adapter.schema.json, examples/cli-adapter/manifest.json,
// and the server's 0.2 handshake response shape.
func TestAdapterSchemaMatchesRuntimeContract(t *testing.T) {
	manifestSchema := compileAdapterSchema(t, "Manifest")
	responseSchema := compileAdapterSchema(t, "HandshakeResponse")
	validators, err := NewValidator()
	if err != nil {
		t.Fatal(err)
	}

	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "examples", "cli-adapter", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatal(err)
	}
	if err = manifestSchema.Validate(manifest); err != nil {
		t.Fatalf("examples/cli-adapter/manifest.json failed adapter.schema.json#/$defs/Manifest: %v", err)
	}

	// Protocol 0.1 must be rejected by adapter.schema.json, matching the server.
	oldManifest := map[string]any{}
	for k, v := range manifest {
		oldManifest[k] = v
	}
	oldManifest["protocol_versions"] = []any{"0.1"}
	if err = manifestSchema.Validate(oldManifest); err == nil {
		t.Fatal("adapter.schema.json accepted protocol_versions=['0.1']; expected rejection")
	}

	// Server handshake response omits mcp_uri and negotiates 0.2.
	response := map[string]any{
		"protocol_version":      "0.2",
		"accepted_capabilities": manifest["capabilities"],
		"api_base_uri":          "https://accp.example/api/v1",
	}
	if err = responseSchema.Validate(response); err != nil {
		t.Fatalf("server handshake response failed adapter.schema.json#/$defs/HandshakeResponse: %v", err)
	}
	if err = validators["M2HandshakeResponse"].Validate(response); err != nil {
		t.Fatalf("server handshake response failed M2HandshakeResponse: %v", err)
	}

	// Optional mcp_uri remains accepted for forward compatibility.
	responseWithMCP := map[string]any{
		"protocol_version":      "0.2",
		"accepted_capabilities": manifest["capabilities"],
		"api_base_uri":          "https://accp.example/api/v1",
		"mcp_uri":               "https://accp.example/mcp",
	}
	if err = responseSchema.Validate(responseWithMCP); err != nil {
		t.Fatalf("handshake response with optional mcp_uri failed adapter.schema.json: %v", err)
	}
}
