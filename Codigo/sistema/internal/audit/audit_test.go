package audit

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

func buildValidChain(t *testing.T, projectID string, count int) []LogEntry {
	t.Helper()
	entries := make([]LogEntry, 0, count)
	prevHash := GenesisHash
	baseTime := time.Date(2027, 3, 15, 10, 0, 0, 0, time.UTC)

	for i := 1; i <= count; i++ {
		canonical, err := CanonicalJSON(map[string]any{
			"seq":   i,
			"event": "WEBHOOK_RECEIVED",
		})
		if err != nil {
			t.Fatalf("CanonicalJSON failed: %v", err)
		}
		entry := LogEntry{
			ProjectID:        projectID,
			Seq:              int64(i),
			Timestamp:        baseTime.Add(time.Duration(i) * time.Second),
			ActorID:          "system:github-webhook",
			ActionType:       "INGEST_EVENT",
			PayloadCanonical: canonical,
			PrevHash:         prevHash,
		}
		entry.Hash = ComputeEntryHash(entry)
		entries = append(entries, entry)
		prevHash = entry.Hash
	}
	return entries
}

func TestCanonicalJSONDeterminism(t *testing.T) {
	a, err := CanonicalJSON(map[string]any{"b": 2, "a": 1, "nested": map[string]any{"z": true, "m": "ok"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b, err := CanonicalJSON(map[string]any{"nested": map[string]any{"m": "ok", "z": true}, "a": 1, "b": 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a != b {
		t.Fatalf("canonical JSON mismatch: %s vs %s", a, b)
	}
	if strings.Contains(a, " ") {
		t.Fatalf("canonical JSON must not contain insignificant spaces: %s", a)
	}
}

func TestVerifyChainEmptyAndUnit(t *testing.T) {
	if err := VerifyChain(nil); err != nil {
		t.Fatalf("empty chain should be valid, got: %v", err)
	}
	unit := buildValidChain(t, "11111111-1111-1111-1111-111111111111", 1)
	if err := VerifyChain(unit); err != nil {
		t.Fatalf("unit chain should be valid, got: %v", err)
	}
}

func TestVerifyChainDetectsTamperingAtAllPositions(t *testing.T) {
	projectID := "22222222-2222-2222-2222-222222222222"

	cases := []struct {
		name   string
		mutate func(entries []LogEntry) []LogEntry
	}{
		{
			name: "tamper payload at j=1",
			mutate: func(e []LogEntry) []LogEntry {
				e[0].PayloadCanonical = `{"event":"TAMPERED","seq":1}`
				return e
			},
		},
		{
			name: "tamper timestamp at middle 1<j<k",
			mutate: func(e []LogEntry) []LogEntry {
				e[2].Timestamp = e[2].Timestamp.Add(time.Minute)
				return e
			},
		},
		{
			name: "tamper prev_hash at j=k",
			mutate: func(e []LogEntry) []LogEntry {
				e[4].PrevHash = strings.Repeat("a", 64)
				return e
			},
		},
		{
			name: "reorder entries",
			mutate: func(e []LogEntry) []LogEntry {
				e[1], e[2] = e[2], e[1]
				return e
			},
		},
		{
			name: "truncate middle entry",
			mutate: func(e []LogEntry) []LogEntry {
				return append(e[:2], e[3:]...)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := buildValidChain(t, projectID, 5)
			mutated := tc.mutate(chain)
			if err := VerifyChain(mutated); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func mustGenerateKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	return pub, priv
}

func TestAnchorSignAndVerifyValidAndKeys(t *testing.T) {
	pub, priv := mustGenerateKeyPair(t)
	otherPub, _ := mustGenerateKeyPair(t)

	chain := buildValidChain(t, "33333333-3333-3333-3333-333333333333", 5)
	anchor, err := SignAnchor(chain[len(chain)-1], priv)
	if err != nil {
		t.Fatalf("SignAnchor failed: %v", err)
	}
	if anchor.AuthScheme != AuthSchemeEd25519 {
		t.Fatalf("expected auth scheme %s, got %s", AuthSchemeEd25519, anchor.AuthScheme)
	}
	if err := VerifyChainAgainstAnchor(chain, anchor, pub); err != nil {
		t.Fatalf("expected valid offline verification, got: %v", err)
	}
	if err := VerifyChainAgainstAnchor(chain, anchor, otherPub); err == nil {
		t.Fatal("expected failure with wrong public key")
	}
	if err := VerifyAnchorSignature(anchor, []byte("short-key")); err == nil {
		t.Fatal("expected error for invalid public key length")
	}
	badSigAnchor := anchor
	badSigAnchor.SignatureHex = "deadbeef"
	if err := VerifyAnchorSignature(badSigAnchor, pub); err == nil {
		t.Fatal("expected error for invalid signature length")
	}
}

func TestAnchorRejectsRewrittenChainCA2(t *testing.T) {
	pub, priv := mustGenerateKeyPair(t)
	projectID := "33333333-3333-3333-3333-333333333333"
	chain := buildValidChain(t, projectID, 5)
	anchor, err := SignAnchor(chain[len(chain)-1], priv)
	if err != nil {
		t.Fatalf("SignAnchor failed: %v", err)
	}

	rewritten := buildValidChain(t, projectID, 5)
	rewritten[0].PayloadCanonical = `{"event":"REWRITTEN","seq":1}`
	prev := GenesisHash
	for i := range rewritten {
		rewritten[i].PrevHash = prev
		rewritten[i].Hash = ComputeEntryHash(rewritten[i])
		prev = rewritten[i].Hash
	}
	if err := VerifyChainAgainstAnchor(rewritten, anchor, pub); err == nil {
		t.Fatal("CA2 failure: rewritten chain must be rejected against external Ed25519 anchor")
	}
}
