// Package hashchain links records with SHA-256, so that changing, removing, or
// reordering a record invalidates every record after it.
//
// A chain detects edits to individual records. It does not detect truncation at
// the end, nor a rewrite of the whole chain by someone who can recompute it.
package hashchain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Genesis is the previous hash of the first record in a chain.
var Genesis = strings.Repeat("0", 2*sha256.Size)

// Sum returns the hash of a record that follows the record with hash prev. The
// record must not contain its own hash.
func Sum(prev string, record any) (string, error) {
	payload, err := json.Marshal(record)
	if err != nil {
		return "", fmt.Errorf("encode chained record: %w", err)
	}
	digest := sha256.New()
	// The line break separates the two parts: neither a hash nor JSON output
	// contains one.
	digest.Write([]byte(prev + "\n"))
	digest.Write(payload)
	return hex.EncodeToString(digest.Sum(nil)), nil
}
