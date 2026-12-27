package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// GenesisHash is H_0: 64 lowercase hexadecimal zero characters.
	GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"
	// AuditDomainPrefix provides explicit domain separation for SHA-256 chain hashing (GF-03).
	AuditDomainPrefix = "gdg-audit-v1"
	// TimestampFormat is the canonical UTC microsecond format shared with PostgreSQL (GF-02).
	TimestampFormat = "2006-01-02T15:04:05.000000Z"
)

// LogEntry represents an immutable record in audit_logs.
type LogEntry struct {
	ProjectID        string    `json:"project_id"`
	Seq              int64     `json:"seq"`
	Timestamp        time.Time `json:"timestamp"`
	ActorID          string    `json:"actor_id"`
	ActionType       string    `json:"action_type"`
	PayloadCanonical string    `json:"payload_canonical"`
	PrevHash         string    `json:"prev_hash"`
	Hash             string    `json:"hash"`
}

// CanonicalJSON produces a deterministic, compact JSON string without HTML escaping.
func CanonicalJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", fmt.Errorf("encode canonical json: %w", err)
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

// ComputeEntryHash computes H_k using the exact canonical format enforced in PostgreSQL (GF-02, GF-03).
func ComputeEntryHash(e LogEntry) string {
	ts := e.Timestamp.UTC().Format(TimestampFormat)
	preimage := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%s|%s",
		AuditDomainPrefix,
		e.ProjectID,
		e.Seq,
		ts,
		e.ActorID,
		e.ActionType,
		e.PayloadCanonical,
		e.PrevHash,
	)
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:])
}

// VerifyChain validates sequential integrity (seq, prev_hash, and SHA-256 digest) from H_0.
func VerifyChain(entries []LogEntry) error {
	if len(entries) == 0 {
		return nil
	}
	expectedPrev := GenesisHash
	projectID := entries[0].ProjectID

	for idx, entry := range entries {
		expectedSeq := int64(idx + 1)
		if entry.ProjectID != projectID {
			return fmt.Errorf("audit chain project mismatch at seq %d: got %s, want %s", expectedSeq, entry.ProjectID, projectID)
		}
		if entry.Seq != expectedSeq {
			return fmt.Errorf("audit chain sequence gap/reorder at index %d: got seq %d, want %d", idx, entry.Seq, expectedSeq)
		}
		if entry.PrevHash != expectedPrev {
			return fmt.Errorf("audit chain broken prev_hash at seq %d", entry.Seq)
		}
		computed := ComputeEntryHash(entry)
		if entry.Hash != computed {
			return fmt.Errorf("audit chain hash mismatch at seq %d", entry.Seq)
		}
		expectedPrev = entry.Hash
	}
	return nil
}

// ErrEmptyChain indicates an anchor cannot be verified against an empty log chain.
var ErrEmptyChain = errors.New("audit chain is empty")
