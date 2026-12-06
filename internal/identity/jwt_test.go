package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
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

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJWKSRotationAndExpiry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	current := jwk{ID: "first", Type: "RSA", Modulus: base64.RawURLEncoding.EncodeToString(key.N.Bytes()), Exponent: "AQAB"}
	unavailable := false
	v, err := NewVerifier("test", "https://test.micro.invalid", "access-test", "http://127.0.0.1/jwks")
	if err != nil {
		t.Fatal(err)
	}
	v.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		if unavailable {
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
		data, err := json.Marshal(map[string][]jwk{"keys": {current}})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	for _, kid := range []string{"first", "rotated"} {
		current.ID = kid
		if _, err := v.key(t.Context(), kid); err != nil {
			t.Fatalf("%s: %v", kid, err)
		}
	}
	unavailable = true
	if _, err := v.key(t.Context(), "unknown"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable JWKS: %v", err)
	}
	if _, err := v.key(t.Context(), "rotated"); err != nil {
		t.Fatalf("live cache: %v", err)
	}
	v.expiresAt = time.Now().Add(-time.Second)
	if _, err := v.key(t.Context(), "rotated"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expired cache: %v", err)
	}
}

func TestJWKSRefreshDoesNotBlockCacheOrCancellation(t *testing.T) {
	v, err := NewVerifier("test", "https://test.micro.invalid", "access-test", "http://127.0.0.1/jwks")
	if err != nil {
		t.Fatal(err)
	}
	cached := &rsa.PublicKey{}
	v.keys = map[string]*rsa.PublicKey{"cached": cached}
	v.expiresAt = time.Now().Add(time.Hour)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	v.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	go func() { _, err := v.key(ctx, "miss"); done <- err }()
	<-started
	defer func() {
		close(release)
		if err := <-done; !errors.Is(err, ErrUnavailable) {
			t.Errorf("refresh completion: %v", err)
		}
	}()
	if got, err := v.key(ctx, "cached"); got != cached || err != nil {
		t.Fatalf("cached key = %v, %v", got, err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := v.key(cancelled, "other"); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait cancellation: %v", err)
	}
}
