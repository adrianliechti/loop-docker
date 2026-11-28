// Test registry running on the guest's loopback interface.
package main

import (
	"log"
	"net"
	"net/http"
	"os"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func main() {
	ref := name.MustParseReference("127.0.0.1:5051/test/base:private")
	listener, err := net.Listen("tcp4", ref.Context().RegistryStr())
	if err != nil {
		log.Fatal(err)
	}
	handler := registry.New()
	go func() {
		log.Fatal(http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, p, ok := r.BasicAuth()
			if !ok || u != "test" || p != "password" {
				w.Header().Set("WWW-Authenticate", `Basic realm="test registry"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			handler.ServeHTTP(w, r)
		})))
	}()
	cfg, err := empty.Image.ConfigFile()
	if err != nil {
		log.Fatal(err)
	}
	cfg.OS, cfg.Architecture = "linux", "arm64"
	cfg.Config = v1.Config{Labels: map[string]string{"test.private-base": "verified"}}
	img, err := mutate.ConfigFile(empty.Image, cfg)
	if err != nil {
		log.Fatal(err)
	}
	if err := remote.Write(ref, img, remote.WithAuth(&authn.Basic{Username: "test", Password: "password"})); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("/run/test-registry.ready", nil, 0600); err != nil {
		log.Fatal(err)
	}
	select {}
}
