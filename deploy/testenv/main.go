// Command testenv generates disposable keys and rules for the Compose integration project.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: testenv <configuration directory>")
	}
	if err := generate(os.Args[1], time.Now().UTC()); err != nil {
		log.Fatal(err)
	}
}

func generate(root string, now time.Time) error {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	template := certificate("integration CA", 1, now)
	template.IsCA, template.BasicConstraintsValid = true, true
	template.KeyUsage = x509.KeyUsageCertSign
	ca, err := x509.CreateCertificate(rand.Reader, template, template, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	jwt, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	jwks, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kid": "integration", "kty": "RSA", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(jwt.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(jwt.E)).Bytes()),
	}}})
	if err != nil {
		return err
	}
	for i, name := range []string{"access", "answers", "appeals", "access-bootstrap"} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		cert := certificate(name, int64(i+2), now)
		cert.DNSNames = []string{name}
		cert.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
		cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
		der, err := x509.CreateCertificate(rand.Reader, cert, template, &key.PublicKey, caKey)
		if err != nil {
			return err
		}
		private, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return err
		}
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
		for file, data := range map[string][]byte{"ca.pem": encode("CERTIFICATE", ca), "cert.pem": encode("CERTIFICATE", der),
			"key.pem": encode("EC PRIVATE KEY", private), "jwks.json": jwks} {
			// The temp root is private on the host. Mount only one service directory in each container.
			if err := os.WriteFile(filepath.Join(dir, file), data, 0644); err != nil {
				return err
			}
		}
	}
	if err := os.WriteFile(filepath.Join(root, "jwt.pem"), encode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(jwt)), 0600); err != nil {
		return err
	}
	return writeRules(root, now, []string{"integration", "authorization"})
}

type testWindow struct {
	TournamentID string    `json:"tournamentId"`
	GameID       string    `json:"gameId"`
	OpensAt      time.Time `json:"opensAt"`
	ClosesAt     time.Time `json:"closesAt"`
}

func writeRules(root string, now time.Time, tournaments []string) error {
	type intakeWindow struct {
		testWindow
		Admitted []string `json:"admittedTeamParticipationIds"`
	}
	var intake []intakeWindow
	var appeal []testWindow
	for _, tournament := range tournaments {
		window := testWindow{tournament, "game", now.Add(-time.Hour), now.Add(time.Hour)}
		intake = append(intake, intakeWindow{window, []string{"team", "other"}})
		appeal = append(appeal, window)
	}
	intakeData, err := json.Marshal(intake)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "answers", "rules.json"), intakeData, 0644); err != nil {
		return err
	}
	appealData, err := json.Marshal(struct {
		Windows []testWindow `json:"windows"`
	}{appeal})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "appeals", "rules.json"), appealData, 0644)
}

func certificate(name string, serial int64, now time.Time) *x509.Certificate {
	return &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(6 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
}

func encode(kind string, data []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data})
}
