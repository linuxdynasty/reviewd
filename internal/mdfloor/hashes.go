package mdfloor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Hashes fingerprints a module's normalized text, keyed by module. The floor
// and the token counts cannot see an edit that keeps a section's size and its
// rule words but changes what it asks for, such as "do" swapped for "do not
// skip". A hash sees every word, so any change to the method is a visible edit
// to the recorded file, made on purpose with the update flag. It is a tripwire
// for review, not proof that an edit is harmless or that one is a weakening.
func Hashes(module, md string) map[string]string {
	sum := sha256.Sum256([]byte(Normalize(md)))
	return map[string]string{module: hex.EncodeToString(sum[:])}
}

// WriteHashes records the fingerprints in path, sorted so the file diffs well.
func WriteHashes(path string, hashes map[string]string) error {
	keys := make([]string, 0, len(hashes))
	for k := range hashes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		kj, _ := json.Marshal(k)
		vj, _ := json.Marshal(hashes[k])
		sep := ","
		if i == len(keys)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "  %s: %s%s\n", kj, vj, sep)
	}
	b.WriteString("}\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// VerifyHashes requires every module's fingerprint to equal the recorded one.
func VerifyHashes(path string, hashes map[string]string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("no hash file at %s: create it with `go test -update-method-floor`", path)}
	}
	rec := map[string]string{}
	if err := json.Unmarshal(raw, &rec); err != nil {
		return []string{fmt.Sprintf("hash file %s is not valid: %v", path, err)}
	}
	var problems []string
	for k, h := range hashes {
		switch want, ok := rec[k]; {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: not in the hash file; record it with `go test -update-method-floor`", k))
		case want != h:
			problems = append(problems, fmt.Sprintf("%s: its text changed; read the diff, and if it is meant, re-record with `go test -update-method-floor`", k))
		}
	}
	for k := range rec {
		if _, ok := hashes[k]; !ok {
			problems = append(problems, fmt.Sprintf("%s: recorded but gone", k))
		}
	}
	sort.Strings(problems)
	return problems
}
