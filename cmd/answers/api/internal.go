package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/ezyxip/micro/internal/answers/httpapi"
)

func internalServer(api httpapi.API) (*http.Server, error) {
	addr := os.Getenv("ANSWERS_INTERNAL_ADDR")
	if addr == "" {
		return nil, nil
	}
	ca, err := os.ReadFile(os.Getenv("ANSWERS_CLIENT_CA_FILE"))
	if err != nil {
		return nil, errors.New("cannot load answers client CA")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid answers client CA")
	}
	mux := http.NewServeMux()
	api.RegisterInternal(mux)
	return &http.Server{
		Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots},
	}, nil
}
