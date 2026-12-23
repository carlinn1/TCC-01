package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Role defines RBAC roles (RNF01).
type Role string

const (
	RoleManager   Role = "MANAGER"
	RoleDeveloper Role = "DEVELOPER"
	RoleAuditor   Role = "AUDITOR"
)

// Claims represents validated JWT identity and role.
type Claims struct {
	Sub  string `json:"sub"`
	Role Role   `json:"role"`
	Exp  int64  `json:"exp"`
	Nbf  int64  `json:"nbf,omitempty"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

type contextKey string

const claimsCtxKey contextKey = "gdg_auth_claims"

// Verifier validates HS256 JWT tokens fail-closed (GF-01).
type Verifier struct {
	secret []byte
	nowFn  func() time.Time
}

// NewVerifier creates a fail-closed HS256 JWT verifier.
func NewVerifier(secret string) (*Verifier, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("jwt secret must not be empty")
	}
	return &Verifier{secret: []byte(secret), nowFn: time.Now}, nil
}

// SignHS256 signs a Claims struct with HS256.
func (v *Verifier) SignHS256(c Claims) (string, error) {
	if !isValidRole(c.Role) {
		return "", fmt.Errorf("invalid role: %s", c.Role)
	}
	hdrBytes, err := json.Marshal(jwtHeader{Alg: "HS256", Typ: "JWT"})
	if err != nil {
		return "", err
	}
	payBytes, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(payBytes)
	sig := v.computeMAC(signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ParseAndValidate strictly enforces alg=="HS256", constant-time HMAC, exp/nbf, and role (GF-01).
func (v *Verifier) ParseAndValidate(token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("malformed jwt")
	}
	if err := validateHeaderHS256(parts[0]); err != nil {
		return Claims{}, err
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, errors.New("invalid jwt signature encoding")
	}
	expected := v.computeMAC(parts[0] + "." + parts[1])
	if !hmac.Equal(sigBytes, expected) {
		return Claims{}, errors.New("invalid jwt signature")
	}
	return v.parseClaims(parts[1])
}

func validateHeaderHS256(encodedHeader string) error {
	raw, err := base64.RawURLEncoding.DecodeString(encodedHeader)
	if err != nil {
		return errors.New("invalid jwt header encoding")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(raw, &hdr); err != nil {
		return errors.New("invalid jwt header json")
	}
	if hdr.Alg != "HS256" {
		return fmt.Errorf("unsupported jwt alg: %s", hdr.Alg)
	}
	return nil
}

func (v *Verifier) parseClaims(encodedPayload string) (Claims, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return Claims{}, errors.New("invalid jwt payload encoding")
	}
	var c Claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return Claims{}, errors.New("invalid jwt claims json")
	}
	nowUnix := v.nowFn().UTC().Unix()
	if c.Exp == 0 || nowUnix >= c.Exp {
		return Claims{}, errors.New("jwt expired")
	}
	if c.Nbf > 0 && nowUnix < c.Nbf {
		return Claims{}, errors.New("jwt not yet valid")
	}
	if c.Sub == "" || !isValidRole(c.Role) {
		return Claims{}, errors.New("invalid jwt subject or role")
	}
	return c, nil
}

func (v *Verifier) computeMAC(signingInput string) []byte {
	mac := hmac.New(sha256.New, v.secret)
	mac.Write([]byte(signingInput))
	return mac.Sum(nil)
}

func isValidRole(r Role) bool {
	return r == RoleManager || r == RoleDeveloper || r == RoleAuditor
}

// RequireRoles returns HTTP middleware enforcing JWT auth (401) and RBAC role check (403).
func (v *Verifier) RequireRoles(allowed ...Role) func(http.Handler) http.Handler {
	roleSet := make(map[Role]struct{}, len(allowed))
	for _, r := range allowed {
		roleSet[r] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHdr := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHdr, "Bearer ") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			claims, err := v.ParseAndValidate(strings.TrimPrefix(authHdr, "Bearer "))
			if err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if _, ok := roleSet[claims.Role]; !ok {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			ctx := context.WithValue(r.Context(), claimsCtxKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ClaimsFromContext retrieves validated JWT claims from request context.
func ClaimsFromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(claimsCtxKey).(Claims)
	return c, ok
}
