package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	BcryptCost          = 12
	MinPasswordBytes    = 8
	MaxPasswordBytes    = 72
	MaxAvatarDecodedLen = 1 << 20        // 1 MiB decoded image
	MaxAvatarEncodedLen = 1400000        // ~1.33 MiB base64 cap before decode (GF-05)
)

var (
	reGitHubUser = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?$`)
	pngMagic     = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	jpegMagic    = []byte{0xFF, 0xD8, 0xFF}
	dummyHash    []byte
)

func init() {
	// GF-02: precompute dummy bcrypt hash for constant-time login when user is not found.
	h, err := bcrypt.GenerateFromPassword([]byte("gdg-dummy-timing-password"), BcryptCost)
	if err == nil {
		dummyHash = h
	}
}

// NormalizeEmail trims spaces and lowercases email, rejecting control chars (GF-03).
func NormalizeEmail(raw string) (string, error) {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if len(cleaned) < 3 || len(cleaned) > 254 || !strings.Contains(cleaned, "@") {
		return "", errors.New("invalid email address")
	}
	if strings.ContainsAny(cleaned, "\r\n\x00 ") {
		return "", errors.New("email contains forbidden characters")
	}
	return cleaned, nil
}

// SanitizeDisplayName strips ASCII control chars and Unicode format/bidi chars (CWE-150).
// If maxRunes > 0, the cleaned string is truncated to at most maxRunes Unicode codepoints.
func SanitizeDisplayName(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if maxRunes > 0 && utf8.RuneCountInString(cleaned) > maxRunes {
		return strings.TrimSpace(string([]rune(cleaned)[:maxRunes]))
	}
	return cleaned
}

// ValidateGitHubUsername validates empty or official GitHub username syntax (GF-06).
func ValidateGitHubUsername(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", nil
	}
	if !reGitHubUser.MatchString(u) || strings.Contains(u, "--") {
		return "", errors.New("invalid github username format")
	}
	return u, nil
}

// HashPassword enforces 8..72 UTF-8 bytes and returns a bcrypt cost-12 hash (GF-02).
func HashPassword(password string) (string, error) {
	raw := []byte(password)
	if len(raw) < MinPasswordBytes || len(raw) > MaxPasswordBytes {
		return "", errors.New("password must be between 8 and 72 bytes")
	}
	hashed, err := bcrypt.GenerateFromPassword(raw, BcryptCost)
	if err != nil {
		return "", err
	}
	return string(hashed), nil
}

// VerifyPassword compares a candidate password against a stored bcrypt hash.
func VerifyPassword(storedHash, candidate string) bool {
	if len([]byte(candidate)) > MaxPasswordBytes {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(candidate)) == nil
}

// DummyPasswordCheck burns constant bcrypt time when an email does not exist (GF-02 / CWE-208).
func DummyPasswordCheck(candidate string) {
	if len(dummyHash) > 0 && len([]byte(candidate)) <= MaxPasswordBytes {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(candidate))
	}
}

// ValidateAvatarDataURL strictly validates PNG/JPEG/WebP data URLs, magic bytes, and <= 1 MiB (GF-05).
func ValidateAvatarDataURL(dataURL string) error {
	if dataURL == "" {
		return nil
	}
	if len(dataURL) > MaxAvatarEncodedLen {
		return errors.New("avatar exceeds maximum allowed size (1 MiB)")
	}
	mime, b64Payload, ok := parseAvatarPrefix(dataURL)
	if !ok {
		return errors.New("avatar must be a base64 PNG, JPEG, or WebP data URL")
	}
	decoded, err := base64.StdEncoding.DecodeString(b64Payload)
	if err != nil || len(decoded) == 0 || len(decoded) > MaxAvatarDecodedLen {
		return errors.New("invalid or oversized avatar base64 payload")
	}
	if !matchesImageMagic(mime, decoded) {
		return errors.New("avatar binary header does not match declared image MIME type")
	}
	return nil
}

func parseAvatarPrefix(dataURL string) (string, string, bool) {
	for _, mime := range []string{"image/png", "image/jpeg", "image/webp"} {
		prefix := "data:" + mime + ";base64,"
		if strings.HasPrefix(dataURL, prefix) {
			return mime, strings.TrimPrefix(dataURL, prefix), true
		}
	}
	return "", "", false
}

func matchesImageMagic(mime string, data []byte) bool {
	switch mime {
	case "image/png":
		return len(data) >= len(pngMagic) && bytes.Equal(data[:len(pngMagic)], pngMagic)
	case "image/jpeg":
		return len(data) >= len(jpegMagic) && bytes.Equal(data[:len(jpegMagic)], jpegMagic)
	case "image/webp":
		return len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
	default:
		return false
	}
}
