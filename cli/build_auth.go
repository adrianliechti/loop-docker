package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/adrianliechti/go-unkernel"
	"github.com/google/go-containerregistry/pkg/authn"
)

// buildctl runs Docker's credential helper protocol inside the VM. The helper
// asks the host keychain for one registry at a time. A build has its own TLS
// certificate and access token because RUN steps share its virtual network.
func attachBuildAuth(ctx context.Context, network *unkernel.Network, files map[string][]byte) (func(), error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	cert := x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Unix(0, 0), // The guest clock may lag behind the host.
		NotAfter:     time.Now().AddDate(1, 0, 0),
		IPAddresses:  []net.IP{net.ParseIP(unkernel.GatewayIP)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	listener, err := network.Listen(0)
	if err != nil {
		return nil, err
	}
	token := rand.Text()
	server := &http.Server{
		Handler:           buildCredentialHandler(token, authn.DefaultKeychain),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	tlsConfig := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(tls.NewListener(listener, tlsConfig))
	}()
	files["timmy-auth-ca.pem"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	files["timmy-auth-curl"] = []byte(fmt.Sprintf("url = \"https://%s/credentials\"\nheader = \"Authorization: Bearer %s\"\ncacert = \"/run/kw-lower/timmy-auth-ca.pem\"\n", listener.Addr(), token))
	return func() {
		server.Close()
		<-done
	}, nil
}

func buildCredentialHandler(token string, keychain authn.Keychain) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/credentials" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			http.Error(w, "invalid registry", http.StatusBadRequest)
			return
		}
		host := strings.TrimSpace(string(raw))
		reg, err := loginRegistry(host)
		if host == "" || err != nil {
			http.Error(w, "invalid registry", http.StatusBadRequest)
			return
		}
		a, err := authn.Resolve(r.Context(), keychain, reg)
		if err != nil {
			http.Error(w, "host credential lookup failed", http.StatusInternalServerError)
			return
		}
		auth, err := authn.Authorization(r.Context(), a)
		if err != nil {
			http.Error(w, "host credential lookup failed", http.StatusInternalServerError)
			return
		}
		cred := struct{ Username, Secret string }{auth.Username, auth.Password}
		if auth.IdentityToken != "" {
			cred.Username = "<token>"
			cred.Secret = auth.IdentityToken
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cred)
	})
}
