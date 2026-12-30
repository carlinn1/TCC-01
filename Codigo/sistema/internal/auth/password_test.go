package auth

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestHashPasswordBoundsAndVerification(t *testing.T) {
	if _, err := HashPassword("short77"); err == nil {
		t.Fatal("password < 8 bytes must be rejected")
	}
	if _, err := HashPassword(strings.Repeat("a", 73)); err == nil {
		t.Fatal("password > 72 bytes must be rejected (GF-02)")
	}
	// 37 two-byte UTF-8 chars = 74 bytes (> 72 bytes)
	if _, err := HashPassword(strings.Repeat("é", 37)); err == nil {
		t.Fatal("multi-byte UTF-8 password > 72 bytes must be rejected")
	}
	hash, err := HashPassword(strings.Repeat("a", 72))
	if err != nil {
		t.Fatalf("72-byte password should succeed: %v", err)
	}
	if !VerifyPassword(hash, strings.Repeat("a", 72)) {
		t.Fatal("VerifyPassword should accept matching password")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("VerifyPassword should reject wrong password")
	}
}

func TestValidateAvatarDataURLMagicBytesAndXSS(t *testing.T) {
	validPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString(append(pngMagic, 0x00, 0x01))
	if err := ValidateAvatarDataURL(validPNG); err != nil {
		t.Fatalf("valid PNG should pass: %v", err)
	}
	validWebP := "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte("RIFF\x00\x00\x00\x00WEBP"))
	if err := ValidateAvatarDataURL(validWebP); err != nil {
		t.Fatalf("valid WebP should pass: %v", err)
	}
	svgXSS := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte("<svg onload=alert(1)/>"))
	if err := ValidateAvatarDataURL(svgXSS); err == nil {
		t.Fatal("SVG avatar must be rejected (GF-05)")
	}
	spoofedPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("<html>not a png</html>"))
	if err := ValidateAvatarDataURL(spoofedPNG); err == nil {
		t.Fatal("HTML spoofed as PNG must be rejected")
	}
	fakeWebP := "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte("RIFF\x00\x00\x00\x00AVI "))
	if err := ValidateAvatarDataURL(fakeWebP); err == nil {
		t.Fatal("AVI disguised as WebP must be rejected (GF-05)")
	}
}

func TestSanitizeDisplayNameStripsControlsAndBidi(t *testing.T) {
	if got := SanitizeDisplayName("  Carlos\u202e \x07Henrique\u200b  ", 120); got != "Carlos Henrique" {
		t.Fatalf("expected clean name, got %q", got)
	}
	if got := SanitizeDisplayName("\u202e\x07\u200b", 120); got != "" {
		t.Fatalf("expected empty after stripping controls/bidi, got %q", got)
	}
	long := strings.Repeat("á", 125)
	if got := SanitizeDisplayName(long, 120); len([]rune(got)) != 120 {
		t.Fatalf("expected truncated 120 runes, got %d", len([]rune(got)))
	}
}
