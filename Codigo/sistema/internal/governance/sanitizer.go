package governance

import (
	"regexp"
	"strings"
)

const (
	MaxTitleChars   = 120
	MaxSummaryChars = 280
)

var (
	reEmail          = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	reURL            = regexp.MustCompile(`(?i)https?://\S+`)
	reMention        = regexp.MustCompile(`@[a-zA-Z0-9_\-]+`)
	reJWT            = regexp.MustCompile(`eyJ[a-zA-Z0-9_\-]+\.[a-zA-Z0-9_\-]+\.[a-zA-Z0-9_\-]+`)
	reHexKey         = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	reHTMLTag        = regexp.MustCompile(`<[^>]*>`)
	reCodeFenc       = regexp.MustCompile("```+")
	reCommitTrailers = regexp.MustCompile(`(?im)^\s*(co-authored-by|signed-off-by|reviewed-by|acked-by)\s*:.*$`)
)

// SanitizeCommitMessage strips PII trailers (Co-authored-by, Signed-off-by, Reviewed-by, Acked-by)
// and email addresses before persisting a commit message to github_commits.
func SanitizeCommitMessage(raw string, maxCodepoints int) string {
	s := foldFullwidthASCII(raw)
	// Strip line-anchored trailers BEFORE stripControlAndBidi removes '\n'.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reCommitTrailers.ReplaceAllString(s, "")
	s = reEmail.ReplaceAllString(s, "[EMAIL]")
	s = reJWT.ReplaceAllString(s, "[TOKEN]")
	s = reHexKey.ReplaceAllString(s, "[SECRET]")
	lines := strings.Split(s, "\n")
	clean := make([]string, 0, len(lines))
	for _, ln := range lines {
		if trimmed := strings.TrimSpace(stripControlAndBidi(ln)); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	return truncateRunes(strings.Join(clean, " "), maxCodepoints)
}

// SanitizeField runs the 5-stage allowlist sanitization pipeline (RNF02, TM-01, GF-01, GF-02).
func SanitizeField(raw string, maxCodepoints int) string {
	s := foldFullwidthASCII(raw)
	s = stripControlAndBidi(s)
	s = redactSensitivePatterns(s)
	// GF-01: strip any remaining angle brackets to prevent </untrusted_git_metadata> escape
	s = strings.NewReplacer("<", "", ">", "").Replace(s)
	s = strings.TrimSpace(s)
	s = truncateRunes(s, maxCodepoints)
	return "<untrusted_git_metadata>" + s + "</untrusted_git_metadata>"
}

// SanitizeTitle sanitizes task_title (max 120 Unicode codepoints).
func SanitizeTitle(raw string) string {
	return SanitizeField(raw, MaxTitleChars)
}

// SanitizeSummary sanitizes issue_pr_summary (max 280 Unicode codepoints).
func SanitizeSummary(raw string) string {
	return SanitizeField(raw, MaxSummaryChars)
}

func foldFullwidthASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0xFF01 && r <= 0xFF5E {
			b.WriteRune(r - 0xFEE0)
			continue
		}
		if r == 0x3000 {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func stripControlAndBidi(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isForbiddenRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isForbiddenRune(r rune) bool {
	if r <= 0x1F || r == 0x7F || r == 0xFEFF {
		return true
	}
	if r >= 0x200B && r <= 0x200F {
		return true
	}
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func redactSensitivePatterns(s string) string {
	s = reEmail.ReplaceAllString(s, "[EMAIL]")
	s = reURL.ReplaceAllString(s, "[URL]")
	s = reMention.ReplaceAllString(s, "[USER]")
	s = reJWT.ReplaceAllString(s, "[TOKEN]")
	s = reHexKey.ReplaceAllString(s, "[SECRET]")
	s = reHTMLTag.ReplaceAllString(s, "")
	s = reCodeFenc.ReplaceAllString(s, "")
	return s
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
