package audit

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"time"
)

const (
	// AuthSchemeEd25519 is the sole permitted external anchor signature scheme (RF10 / RFC 8032).
	AuthSchemeEd25519 = "ED25519"
	// AnchorDomainPrefix provides domain separation for Ed25519 anchor signatures (GF-03).
	AnchorDomainPrefix = "gdg-anchor-v1"
)

// Anchor represents an externally signed WORM checkpoint over M_k = (project_id, seq, timestamp, H_k).
type Anchor struct {
	ProjectID    string
	Seq          int64
	AnchoredAt   time.Time
	HeadHash     string
	AuthScheme   string
	SignatureHex string
}

func buildAnchorMessage(a Anchor) []byte {
	ts := a.AnchoredAt.UTC().Format(TimestampFormat)
	msg := fmt.Sprintf("%s|%s|%d|%s|%s", AnchorDomainPrefix, a.ProjectID, a.Seq, ts, a.HeadHash)
	return []byte(msg)
}

// SignAnchor signs the canonical tuple M_k with an Ed25519 private key.
func SignAnchor(head LogEntry, priv ed25519.PrivateKey) (Anchor, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return Anchor{}, fmt.Errorf("invalid ed25519 private key length: got %d, want %d", len(priv), ed25519.PrivateKeySize)
	}
	anchor := Anchor{
		ProjectID:  head.ProjectID,
		Seq:        head.Seq,
		AnchoredAt: head.Timestamp.UTC(),
		HeadHash:   head.Hash,
		AuthScheme: AuthSchemeEd25519,
	}
	sig := ed25519.Sign(priv, buildAnchorMessage(anchor))
	anchor.SignatureHex = hex.EncodeToString(sig)
	return anchor, nil
}

// VerifyAnchorSignature validates the Ed25519 signature over M_k without panicking on malformed inputs (GF-07).
func VerifyAnchorSignature(a Anchor, pub ed25519.PublicKey) error {
	if a.AuthScheme != AuthSchemeEd25519 {
		return fmt.Errorf("unsupported anchor auth scheme: %s", a.AuthScheme)
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid ed25519 public key length: got %d, want %d", len(pub), ed25519.PublicKeySize)
	}
	sig, err := hex.DecodeString(a.SignatureHex)
	if err != nil {
		return fmt.Errorf("invalid anchor signature hex: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("invalid ed25519 signature length: got %d, want %d", len(sig), ed25519.SignatureSize)
	}
	msg := buildAnchorMessage(a)
	if !ed25519.Verify(pub, msg, sig) {
		return fmt.Errorf("invalid ed25519 signature for anchor seq %d", a.Seq)
	}
	return nil
}

// VerifyChainAgainstAnchor performs offline CA2 verification: signature + chain integrity + head hash match.
func VerifyChainAgainstAnchor(entries []LogEntry, anchor Anchor, pub ed25519.PublicKey) error {
	if err := VerifyAnchorSignature(anchor, pub); err != nil {
		return err
	}
	if len(entries) == 0 {
		return ErrEmptyChain
	}
	if int64(len(entries)) < anchor.Seq || anchor.Seq <= 0 {
		return fmt.Errorf("chain length %d does not cover anchor seq %d", len(entries), anchor.Seq)
	}
	prefix := entries[:anchor.Seq]
	if err := VerifyChain(prefix); err != nil {
		return err
	}
	head := prefix[len(prefix)-1]
	if head.ProjectID != anchor.ProjectID {
		return fmt.Errorf("anchor project mismatch: got %s, want %s", head.ProjectID, anchor.ProjectID)
	}
	if head.Hash != anchor.HeadHash {
		return fmt.Errorf("CA2 tamper detected: recalculated head hash %s != anchored %s", head.Hash, anchor.HeadHash)
	}
	return nil
}
