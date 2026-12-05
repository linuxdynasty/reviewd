package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSchemaForProofIDsEmptyReturnsBaseSchema(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"", "   "}} {
		got, err := schemaForProofIDs(ids)
		if err != nil {
			t.Fatalf("schemaForProofIDs(%v) error = %v", ids, err)
		}
		if !bytes.Equal(got, reportSchema) {
			t.Errorf("schemaForProofIDs(%v) modified base schema", ids)
		}
	}
}

func TestSchemaForProofIDsConstrainsRequirementEnumAndStrictShape(t *testing.T) {
	got, err := schemaForProofIDs([]string{"focused-tests", " ", "contract-golden", "focused-tests", " race "})
	if err != nil {
		t.Fatalf("schemaForProofIDs() error = %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}

	assertStrictObjectSchema(t, "$", doc)

	props := doc["properties"].(map[string]any)
	proof := props["proof"].(map[string]any)

	// OpenAI/Codex strict structured outputs and Anthropic Claude (--json-schema)
	// reject minItems (>1 on Claude, strict mode on OpenAI) and maxItems.
	for _, forbidden := range []string{"minItems", "maxItems", "uniqueItems"} {
		if _, exists := proof[forbidden]; exists {
			t.Errorf("proof schema contains strict-unsafe keyword %q: %s", forbidden, got)
		}
	}

	desc, _ := proof["description"].(string)
	for _, want := range []string{"focused-tests", "contract-golden", "race"} {
		if !strings.Contains(desc, want) {
			t.Errorf("proof.description = %q, want %q named", desc, want)
		}
	}

	items := proof["items"].(map[string]any)
	itemProps := items["properties"].(map[string]any)
	reqProp := itemProps["requirement"].(map[string]any)
	rawEnum, ok := reqProp["enum"].([]any)
	if !ok {
		t.Fatalf("proof.items.properties.requirement.enum missing: %s", got)
	}
	var gotEnum []string
	for _, v := range rawEnum {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("enum element %T is not string", v)
		}
		gotEnum = append(gotEnum, s)
	}
	wantEnum := []string{"focused-tests", "contract-golden", "race"}
	if !slices.Equal(gotEnum, wantEnum) {
		t.Errorf("requirement enum = %v, want %v", gotEnum, wantEnum)
	}

	// Deterministic across repeated calls.
	got2, err := schemaForProofIDs([]string{"focused-tests", "contract-golden", "race"})
	if err != nil {
		t.Fatalf("second schemaForProofIDs() error = %v", err)
	}
	if !bytes.Equal(got, got2) {
		t.Errorf("schemaForProofIDs() is non-deterministic:\n1: %s\n2: %s", got, got2)
	}
}

// assertStrictObjectSchema verifies every object schema node satisfies OpenAI
// and Anthropic strict structured output rules: additionalProperties is false
// and every property key appears in required.
func assertStrictObjectSchema(t *testing.T, path string, node map[string]any) {
	t.Helper()
	if node["type"] == "object" {
		if ap, ok := node["additionalProperties"].(bool); !ok || ap {
			t.Errorf("%s: additionalProperties = %v, want false", path, node["additionalProperties"])
		}
		props, _ := node["properties"].(map[string]any)
		rawReq, _ := node["required"].([]any)
		reqSet := make(map[string]bool, len(rawReq))
		for _, r := range rawReq {
			if s, ok := r.(string); ok {
				reqSet[s] = true
			}
		}
		for k, v := range props {
			if !reqSet[k] {
				t.Errorf("%s: property %q missing from required", path, k)
			}
			if child, ok := v.(map[string]any); ok {
				assertStrictObjectSchema(t, path+"."+k, child)
			}
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		assertStrictObjectSchema(t, path+"[]", items)
	}
}

func TestAdaptersReceiveProofConstrainedSchema(t *testing.T) {
	ids := []string{"focused-tests", "contract-golden"}
	const reportJSON = `{"verdict":"clean","proof_tier":"unit","summary":[],"not_checked":[],"findings":[],"proof":[]}`

	t.Run("muse", func(t *testing.T) {
		bin, logFile := fakeMuse(t, "echo '"+reportJSON+"'")
		if _, err := (Muse{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("Muse.Review() error = %v", err)
		}
		got := readLog(t, logFile)
		raw := got[strings.Index(got, "SCHEMA: ")+len("SCHEMA: "):]
		assertSchemaHasEnum(t, strings.SplitN(raw, "\nPROMPT: ", 2)[0], ids)
	})

	t.Run("codex", func(t *testing.T) {
		body := `
cat >/dev/null
out=""
schema=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --output-schema) schema="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cp "$schema" "$(dirname "$0")/captured.schema.json"
printf '%s\n' '` + reportJSON + `' > "$out"
`
		bin, logFile := fakeCLI(t, "codex", body)
		if _, err := (Codex{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("Codex.Review() error = %v", err)
		}
		schemaBytes, err := os.ReadFile(filepath.Join(filepath.Dir(logFile), "captured.schema.json"))
		if err != nil {
			t.Fatalf("read captured codex schema: %v", err)
		}
		assertSchemaHasEnum(t, string(schemaBytes), ids)
	})

	t.Run("claude", func(t *testing.T) {
		envelope := `{"type":"result","structured_output":` + reportJSON + `}`
		body := `
cat >/dev/null
while [ $# -gt 0 ]; do
  case "$1" in
    --json-schema) printf '%s' "$2" > "$(dirname "$0")/captured.schema.json"; shift 2 ;;
    *) shift ;;
  esac
done
printf '%s\n' '` + envelope + `'
`
		bin, logFile := fakeCLI(t, "claude", body)
		if _, err := (Claude{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("Claude.Review() error = %v", err)
		}
		schemaBytes, err := os.ReadFile(filepath.Join(filepath.Dir(logFile), "captured.schema.json"))
		if err != nil {
			t.Fatalf("read captured claude schema: %v", err)
		}
		assertSchemaHasEnum(t, string(schemaBytes), ids)
	})

	t.Run("opencode", func(t *testing.T) {
		ocStream, _ := json.Marshal(map[string]any{"type": "text", "part": map[string]any{"type": "text", "text": reportJSON}})
		bin, logFile := fakeCLI(t, "opencode", "cat > \"$(dirname \"$0\")/stdin\"\nprintf '%s\\n' '"+string(ocStream)+"'")
		if _, err := (OpenCode{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("OpenCode.Review() error = %v", err)
		}
		assertPromptContainsSchemaEnum(t, filepath.Join(filepath.Dir(logFile), "stdin"), ids)
	})

	t.Run("cursor", func(t *testing.T) {
		curEnv, _ := json.Marshal(map[string]any{"result": reportJSON})
		bin, logFile := fakeCLI(t, "cursor-agent", "cat > \"$(dirname \"$0\")/stdin\"\nprintf '%s\\n' '"+string(curEnv)+"'")
		if _, err := (Cursor{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("Cursor.Review() error = %v", err)
		}
		assertPromptContainsSchemaEnum(t, filepath.Join(filepath.Dir(logFile), "stdin"), ids)
	})

	t.Run("pi", func(t *testing.T) {
		bin, logFile := fakeCLI(t, "pi", "cat > \"$(dirname \"$0\")/stdin\"\nprintf '%s\\n' '"+reportJSON+"'")
		if _, err := (Pi{Bin: bin}).Review(context.Background(), Request{Workspace: t.TempDir(), Prompt: "p", ProofIDs: ids}); err != nil {
			t.Fatalf("Pi.Review() error = %v", err)
		}
		assertPromptContainsSchemaEnum(t, filepath.Join(filepath.Dir(logFile), "stdin"), ids)
	})
}

func assertPromptContainsSchemaEnum(t *testing.T, stdinFile string, wantIDs []string) {
	t.Helper()
	raw, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	idx := strings.Index(string(raw), schemaNote)
	if idx < 0 {
		t.Fatalf("stdin missing schemaNote:\n%s", raw)
	}
	assertSchemaHasEnum(t, string(raw[idx+len(schemaNote):]), wantIDs)
}

func assertSchemaHasEnum(t *testing.T, raw string, wantIDs []string) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &doc); err != nil {
		t.Fatalf("schema is not valid JSON: %v\nraw: %s", err, raw)
	}
	assertStrictObjectSchema(t, "$", doc)
	reqProp := doc["properties"].(map[string]any)["proof"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["requirement"].(map[string]any)
	rawEnum, ok := reqProp["enum"].([]any)
	if !ok {
		t.Fatalf("requirement enum missing in schema:\n%s", raw)
	}
	var got []string
	for _, v := range rawEnum {
		got = append(got, v.(string))
	}
	if !slices.Equal(got, wantIDs) {
		t.Errorf("requirement enum = %v, want %v", got, wantIDs)
	}
}
