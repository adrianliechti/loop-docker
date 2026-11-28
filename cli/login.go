package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/config/configfile"
	"github.com/docker/cli/cli/config/credentials"
	"github.com/docker/cli/cli/config/types"
	"github.com/gofrs/flock"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/spf13/pflag"
)

// Docker Hub uses different names for login, image references and its v2 API.
func loginRegistry(server string) (name.Registry, error) {
	switch server {
	case "", authn.DefaultAuthKey, "registry-1.docker.io":
		server = name.DefaultRegistry
	}
	return name.NewRegistry(server, name.StrictValidation)
}

func (cmd Command) login(ctx context.Context, args []string) error {
	f := pflag.NewFlagSet("login", pflag.ContinueOnError)
	f.SetOutput(cmd.Stdout)
	username := f.StringP("username", "u", "", "Registry username")
	password := f.StringP("password", "p", "", "Password or access token (use - to read from stdin)")
	passwordStdin := f.Bool("password-stdin", false, "Read the password or access token from stdin")
	_ = f.MarkHidden("password")
	f.Usage = func() {
		fmt.Fprintf(cmd.Stdout, "Usage: %s login [OPTIONS] [REGISTRY]\n", cmd.Name)
		f.PrintDefaults()
	}
	if err := f.Parse(args); errors.Is(err, pflag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if f.NArg() > 1 {
		return errors.New("login accepts one registry hostname, optionally with a port")
	}
	reg, err := loginRegistry(f.Arg(0))
	if err != nil {
		return err
	}
	if *passwordStdin && f.Changed("password") && *password != "-" {
		return errors.New("choose --password or --password-stdin")
	}
	if *password == "-" {
		*passwordStdin = true
	}
	if (*passwordStdin || f.Changed("password")) && *username == "" {
		return errors.New("a password requires --username")
	}

	key := reg.RegistryStr()
	if key == name.DefaultRegistry {
		key = authn.DefaultAuthKey
	}
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		dir = config.Dir()
	}
	tty := hostTerminal(cmd.Stdin, cmd.Stderr, true)
	if *username == "" {
		if f.Changed("username") {
			return errors.New("username is empty")
		}
		cf, err := loginConfig(dir)
		if err != nil {
			return err
		}
		saved, err := cf.GetAuthConfig(key)
		if err != nil {
			return fmt.Errorf("read credentials for %s: %w", reg, err)
		}
		if saved.Password != "" || saved.IdentityToken != "" || saved.RegistryToken != "" {
			if err := verifyLogin(ctx, reg, saved); err == nil {
				fmt.Fprintln(cmd.Stdout, "Login Succeeded")
				return nil
			} else if tty == nil {
				return err
			}
		}
	}
	if *username == "" {
		if tty == nil {
			return errors.New("use --username and --password-stdin when logging in from a pipe")
		}
		fmt.Fprint(cmd.Stderr, "Username: ")
		line, err := readLoginLine(ctx, cmd.Stdin)
		if err != nil {
			return err
		}
		*username = strings.TrimSpace(line)
	}
	if *username == "" {
		return errors.New("username is empty")
	}
	switch {
	case *passwordStdin:
		var data bytes.Buffer
		if err := copyInput(ctx, &data, cmd.Stdin); err != nil {
			return err
		}
		*password = strings.TrimSuffix(strings.TrimSuffix(data.String(), "\n"), "\r")
	case !f.Changed("password"):
		if tty == nil {
			return errors.New("use --password-stdin to supply the registry password")
		}
		if err := tty.DisableEcho(); err != nil {
			return err
		}
		fmt.Fprint(cmd.Stderr, "Password: ")
		*password, err = readLoginLine(ctx, cmd.Stdin)
		tty.Reset()
		fmt.Fprintln(cmd.Stderr)
		if err != nil {
			return err
		}
	}
	if *password == "" {
		return errors.New("password is empty")
	}
	entry := types.AuthConfig{ServerAddress: key, Username: *username, Password: *password}
	if err := verifyLogin(ctx, reg, entry); err != nil {
		return err
	}
	if err := storeLogin(ctx, dir, entry); err != nil {
		return fmt.Errorf("save credentials for %s: %w", reg, err)
	}
	fmt.Fprintln(cmd.Stdout, "Login Succeeded")
	return nil
}

// A terminal in line mode supplies one line per read. End the cancellable
// input pump on newline so an interactive prompt doesn't wait for EOF.
type loginLine struct{ bytes.Buffer }

func (line *loginLine) Write(p []byte) (int, error) {
	if i := bytes.IndexByte(p, '\n'); i >= 0 {
		line.Buffer.Write(p[:i])
		return i + 1, io.EOF
	}
	return line.Buffer.Write(p)
}

func readLoginLine(ctx context.Context, input *os.File) (string, error) {
	var line loginLine
	err := copyInput(ctx, &line, input)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSuffix(line.String(), "\r"), nil
}

func loginConfig(dir string) (*configfile.ConfigFile, error) {
	cf, err := config.Load(dir)
	if err != nil {
		return nil, err
	}
	if !cf.ContainsAuth() {
		cf.CredentialsStore = credentials.DetectDefaultStore(cf.CredentialsStore)
	}
	return cf, nil
}

func storeLogin(ctx context.Context, dir string, entry types.AuthConfig) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Each save rewrites config.json. Reload it under the lock so concurrent
	// loop-docker logins for different registries preserve each other's entries.
	lock := flock.New(filepath.Join(dir, ".loop-docker-login.lock"))
	if _, err := lock.TryLockContext(ctx, 50*time.Millisecond); err != nil {
		return err
	}
	defer lock.Close()
	cf, err := loginConfig(dir)
	if err != nil {
		return err
	}
	return cf.GetCredentialsStore(entry.ServerAddress).Store(entry)
}

func verifyLogin(ctx context.Context, reg name.Registry, entry types.AuthConfig) error {
	auth := authn.FromConfig(authn.AuthConfig{
		Username: entry.Username, Password: entry.Password, IdentityToken: entry.IdentityToken, RegistryToken: entry.RegistryToken,
	})
	rt, err := transport.NewWithContext(ctx, reg, auth, remote.DefaultTransport, nil)
	if err != nil {
		return fmt.Errorf("login to %s: %w", reg, err)
	}
	// The transport negotiates Basic or Bearer. For Basic the credential
	// check happens on this authenticated request, after the initial ping.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+reg.RegistryStr()+"/v2/", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		return fmt.Errorf("login to %s: %w", reg, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("login to %s: %s", reg, resp.Status)
	}
	return nil
}
