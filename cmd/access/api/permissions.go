package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ezyxip/micro/internal/access"
	"github.com/ezyxip/micro/internal/access/httpapi"
	"github.com/ezyxip/micro/internal/identity"
	"github.com/ezyxip/micro/internal/servicehttp"
)

func accessAPI(ctx context.Context, mux *http.ServeMux) (*httpapi.API, func(), error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		if os.Getenv("ACCESS_INTERNAL_ADDR") != "" || os.Getenv("AUTH_ISSUER") != "" || os.Getenv("AUTH_AUDIENCE") != "" || os.Getenv("AUTH_JWKS_URL") != "" {
			return nil, nil, errors.New("DATABASE_URL required for access routes")
		}
		return nil, func() {}, nil
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, nil, errors.New("invalid access database configuration")
	}
	var verifier httpapi.Identity
	issuer, audience, jwks := os.Getenv("AUTH_ISSUER"), os.Getenv("AUTH_AUDIENCE"), os.Getenv("AUTH_JWKS_URL")
	if issuer != "" || audience != "" || jwks != "" {
		value, err := identity.NewVerifier(os.Getenv("APP_ENV"), issuer, audience, jwks)
		if err != nil {
			pool.Close()
			return nil, nil, err
		}
		verifier = value
	}
	mux.HandleFunc("GET /readyz", servicehttp.Ready(pool.Ping))
	return httpapi.New(access.NewPostgres(pool), verifier), pool.Close, nil
}

func internalServer(api *httpapi.API) (*http.Server, error) {
	addr := os.Getenv("ACCESS_INTERNAL_ADDR")
	if addr == "" {
		return nil, nil
	}
	ca, err := os.ReadFile(os.Getenv("ACCESS_CLIENT_CA_FILE"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid service CA")
	}
	mux := http.NewServeMux()
	api.RegisterInternal(mux)
	return &http.Server{
		Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots},
	}, nil
}
