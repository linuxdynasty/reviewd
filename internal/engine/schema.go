package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// schemaNote introduces the report schema in the prompt for engines without a
// CLI schema flag (opencode, cursor, pi).
const schemaNote = "\n\n# Report schema\n\nYour final message is one JSON object matching this JSON Schema exactly, with " +
	"no other field names, no code fence and no other text. In `proof`, the id from " +
	"`packet/proof.md` goes in `requirement`.\n\n"

// schemaForProofIDs returns the JSON Schema for one review request. When
// proofIDs contains at least one non-blank id, it constrains
// proof.items.properties.requirement to an exact enum of the deduplicated ids
// (preserving order) and names all required ids in proof.description.
//
// Array length keywords (minItems, maxItems, uniqueItems) are intentionally
// omitted to stay within the strict JSON Schema subset accepted by all native
// structured-output engines: OpenAI/Codex strict schemas reject or stall on
// array bounds, and Anthropic Claude's --json-schema rejects maxItems and any
// minItems > 1 (whereas multi-surface PRs routinely require 2-8 proof rows).
// Runtime proof completeness is enforced by findings.CheckWithProof and the
// omission-retry guard in internal/review.
func schemaForProofIDs(proofIDs []string) ([]byte, error) {
	ids := dedupeProofIDs(proofIDs)
	if len(ids) == 0 {
		return reportSchema, nil
	}

	var doc map[string]any
	if err := json.Unmarshal(reportSchema, &doc); err != nil {
		return nil, fmt.Errorf("engine: parse embedded report schema: %w", err)
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok {
		return nil, errors.New("engine: embedded report schema missing properties")
	}
	proof, ok := props["proof"].(map[string]any)
	if !ok {
		return nil, errors.New("engine: embedded report schema missing proof property")
	}
	items, ok := proof["items"].(map[string]any)
	if !ok {
		return nil, errors.New("engine: embedded report schema missing proof.items")
	}
	itemProps, ok := items["properties"].(map[string]any)
	if !ok {
		return nil, errors.New("engine: embedded report schema missing proof.items.properties")
	}
	reqProp, ok := itemProps["requirement"].(map[string]any)
	if !ok {
		return nil, errors.New("engine: embedded report schema missing proof.items.properties.requirement")
	}

	proof["description"] = fmt.Sprintf(
		"Required: include one row for each required proof id from packet/proof.md (%d total): %s.",
		len(ids), strings.Join(ids, ", "),
	)
	reqProp["enum"] = ids
	reqProp["description"] = "Exact required proof id from packet/proof.md."

	out, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("engine: marshal report schema: %w", err)
	}
	return out, nil
}

func dedupeProofIDs(proofIDs []string) []string {
	if len(proofIDs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(proofIDs))
	out := make([]string, 0, len(proofIDs))
	for _, raw := range proofIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
