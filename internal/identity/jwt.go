// Package identity validates the identity claims of externally issued tokens.
package identity

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrInvalid     = errors.New("invalid bearer token")
	ErrUnavailable = errors.New("identity provider unavailable")
)

type Verifier struct {
	jwksURL string
	parser  *jwt.Parser
	client  *http.Client

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	expiresAt time.Time
	retryAt   time.Time
	failed    bool
	loading   *keyRefresh
}

type keyRefresh struct {
    done chan struct{}
    keys map[string]*rsa.PublicKey
    err error
}

func NewVerifier(environment, issuer, audience, jwksURL string) (*Verifier, error) {
	issuerURL, err := url.Parse(issuer)
	if err != nil || issuerURL.Scheme != "https" || issuerURL.Host == "" || issuerURL.User != nil || audience == "" {
		return nil, errors.New("invalid JWT issuer or audience")
	}
	jwks, err := url.Parse(jwksURL)
	if err != nil || jwks.User != nil || jwks.Fragment != "" {
		return nil, errors.New("invalid JWKS URL")
	}
	switch environment {
	case "development", "test":
		expectedIssuer := "https://" + environment + ".micro.invalid"
		localJWKS := jwks.Scheme == "http" && (jwks.Hostname() == "127.0.0.1" || jwks.Hostname() == "::1")
		fixture := jwks.Scheme == "file" && jwks.Host == "" && filepath.IsAbs(jwks.Path) && jwks.RawQuery == ""
		if issuer != expectedIssuer || audience != "access-"+environment ||
			(jwks.Scheme != "https" && !localJWKS && !fixture) {
			return nil, errors.New("test JWT settings require a dedicated issuer, audience and trusted JWKS endpoint")
		}
	case "stage", "production":
		if jwks.Scheme != "https" || jwks.Host == "" || strings.HasSuffix(issuerURL.Hostname(), ".micro.invalid") ||
			audience == "access-test" || audience == "access-development" {
			return nil, errors.New("external HTTPS issuer and JWKS required")
		}
	default:
		return nil, errors.New("unknown authentication environment")
	}
	return &Verifier{
		jwksURL: jwksURL,
		parser: jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(issuer),
			jwt.WithAudience(audience), jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second), jwt.WithStrictDecoding()),
		client: &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

func (v *Verifier) Subject(ctx context.Context, bearer string) (string, error) {
	scheme, raw, ok := strings.Cut(bearer, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(raw) > 16384 {
		return "", ErrInvalid
	}
	claims := new(jwt.RegisteredClaims)
	token, err := v.parser.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		kid, ok := token.Header["kid"].(string)
		if !ok || kid == "" || token.Header["typ"] != "at+jwt" {
			return nil, ErrInvalid
		}
		return v.key(ctx, kid)
	})
	if errors.Is(err, ErrUnavailable) {
		return "", ErrUnavailable
	}
	if err != nil || !token.Valid || claims.Subject == "" || strings.TrimSpace(claims.Subject) != claims.Subject {
		return "", ErrInvalid
	}
	return claims.Subject, nil
}

func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
    v.mu.Lock()
    now := time.Now()
    if key := v.keys[kid]; key != nil && now.Before(v.expiresAt) {
        v.mu.Unlock()
        return key, nil
    }
    if refresh := v.loading; refresh != nil {
        v.mu.Unlock()
        select {
        case <-ctx.Done():
            return nil, errors.Join(ErrUnavailable, ctx.Err())
        case <-refresh.done:
            return refresh.key(kid)
        }
    }
    if now.Before(v.retryAt) {
        failed := v.failed || !now.Before(v.expiresAt)
        v.mu.Unlock()
        if failed {
            return nil, ErrUnavailable
        }
        return nil, ErrInvalid
    }
    refresh := &keyRefresh{done: make(chan struct{})}
    v.loading = refresh
    v.mu.Unlock()

    refresh.keys, refresh.err = v.fetch(ctx)

    v.mu.Lock()
    now = time.Now()
    v.failed = refresh.err != nil
    if !v.failed {
        v.keys, v.expiresAt = refresh.keys, now.Add(5*time.Minute)
    }
    // A positive refresh leaves room for an immediately rotated key.
    // Throttle misses and upstream failures to bound load from unknown IDs.
    if ctx.Err() == nil && (v.failed || refresh.keys[kid] == nil) {
        v.retryAt = now.Add(2*time.Second)
    }
    v.loading = nil
    close(refresh.done)
    v.mu.Unlock()
    return refresh.key(kid)
}

func (r *keyRefresh) key(kid string) (*rsa.PublicKey, error) {
    if r.err != nil {
        return nil, errors.Join(ErrUnavailable, r.err)
    }
    if key := r.keys[kid]; key != nil {
        return key, nil
    }
    return nil, ErrInvalid
}

type jwk struct {
	ID        string `json:"kid"`
	Type      string `json:"kty"`
	Algorithm string `json:"alg"`
	Use       string `json:"use"`
	Modulus   string `json:"n"`
	Exponent  string `json:"e"`
}

func (v *Verifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	body, err := v.openKeys(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	const maxJWKS = 1 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxJWKS+1))
	if err != nil || len(data) > maxJWKS {
		return nil, ErrUnavailable
	}
	return parseKeys(data)
}

func (v *Verifier) openKeys(ctx context.Context) (io.ReadCloser, error) {
	if strings.HasPrefix(v.jwksURL, "file:") {
		u, err := url.Parse(v.jwksURL)
		if err != nil {
			return nil, err
		}
		return os.Open(u.Path)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := v.client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, ErrUnavailable
	}
	return response.Body, nil
}

func parseKeys(data []byte) (map[string]*rsa.PublicKey, error) {
	var set struct{ Keys []jwk }
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, candidate := range set.Keys {
		if candidate.Type != "RSA" || candidate.ID == "" ||
			(candidate.Algorithm != "" && candidate.Algorithm != "RS256") ||
			(candidate.Use != "" && candidate.Use != "sig") {
			continue
		}
		n, nErr := base64.RawURLEncoding.DecodeString(candidate.Modulus)
		e, eErr := base64.RawURLEncoding.DecodeString(candidate.Exponent)
		modulus := new(big.Int).SetBytes(n)
		exponent := new(big.Int).SetBytes(e)
		if nErr != nil || eErr != nil || modulus.BitLen() < 2048 || modulus.BitLen() > 8192 ||
			!exponent.IsInt64() || exponent.Int64() < 3 || exponent.Int64() > 2147483647 || exponent.Bit(0) == 0 ||
			keys[candidate.ID] != nil {
			return nil, ErrUnavailable
		}
		keys[candidate.ID] = &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}
	}
	return keys, nil
}
