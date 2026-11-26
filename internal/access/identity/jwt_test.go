package identity

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyJWT(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := json.NewEncoder(w).Encode(map[string][]jwk{"keys": {{
			ID: "key", Type: "RSA", Algorithm: "RS256", Use: "sig",
			Modulus:  base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			Exponent: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}}); err != nil {
			t.Error(err)
		}
	}))
	defer jwks.Close()
	const issuer, audience = "https://test.micro.invalid", "access-test"
	v, err := NewVerifier("test", issuer, audience, jwks.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, issuer, audience, kid, tokenType string
		expires                                time.Duration
		valid                                  bool
	}{
		{"valid", issuer, audience, "key", "at+jwt", time.Hour, true},
		{"wrong issuer", "https://other.invalid", audience, "key", "at+jwt", time.Hour, false},
		{"wrong audience", issuer, "other", "key", "at+jwt", time.Hour, false},
		{"wrong type", issuer, audience, "key", "JWT", time.Hour, false},
		{"unknown key", issuer, audience, "unknown", "at+jwt", time.Hour, false},
		{"expired", issuer, audience, "key", "at+jwt", -time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
				Issuer: tc.issuer, Audience: jwt.ClaimStrings{tc.audience}, Subject: "user-1",
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(tc.expires)),
			})
			token.Header["typ"], token.Header["kid"] = tc.tokenType, tc.kid
			signed, err := token.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := v.Subject(t.Context(), "Bearer "+signed)
			if tc.valid && (err != nil || subject != "user-1") || !tc.valid && !errors.Is(err, ErrInvalid) {
				t.Fatalf("unexpected subject %q or error %v", subject, err)
			}
		})
	}
	if _, err := NewVerifier("production", issuer, audience, jwks.URL); err == nil {
		t.Fatal("production accepted test identity settings")
	}
}
