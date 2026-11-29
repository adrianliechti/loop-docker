package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/go-unkernel"
	"github.com/docker/cli/pkg/kvfile"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/spf13/pflag"
)

type runOptions struct {
	interactive, tty    bool
	image               string
	pull, workdir, user string
	entrypoint          []string // Replaces the image's entrypoint and command unless nil.
	platform            v1.Platform
	command             []string
	env                 []string
	ports               []publishedPort
	volumes             []volume

	// The rest is for a service of compose run. It has no flag of run.
	hostname string          // The default is "timmy".
	hosts    []string        // Lines for the container's /etc/hosts.
	files    []containerFile // Its configs and secrets that are not files of the host.
	forwards []forward       // The other services, as this one reaches them.
	started  func()          // Called when the container's process exists.
	// Called with the network of the guest when it has one, so that other
	// services can reach it, and with nil when it is gone.
	attached func(*unkernel.Network)
	// When the context ends, the container gets stopSignal, or the image's
	// own, and stopGrace to exit. With no grace the guest ends at once.
	stopSignal string
	stopGrace  time.Duration
}

// A forward gives the guest a TCP service at an address outside its network:
// what the guest connects to there is passed on to a connection from dial.
type forward struct {
	ip   string
	port uint16
	dial func() (net.Conn, error)
}
type publishedPort struct {
	protocol, address string
	guest             uint16
}

// A containerFile is a file that the container can read but not change, with
// content that is given rather than found on the host.
type containerFile struct {
	target, content string
	mode            uint32
	uid, gid        int64 // The owner, or -1 for the one that the container runs as.
}
type volume struct {
	source, target  string
	named, readonly bool
}

// ExitStatus is the nonzero exit code reported by a container.
type ExitStatus int

// ExitCode returns the status to propagate from the parent CLI.
func (e ExitStatus) ExitCode() int { return int(e) }

func (e ExitStatus) Error() string { return fmt.Sprintf("container exited with status %d", int(e)) }

func parseRun(args []string, help io.Writer, name string) (runOptions, error) {
	var o runOptions
	f := pflag.NewFlagSet("run", pflag.ContinueOnError)
	f.SetOutput(help)
	f.SetInterspersed(false)
	var platform platformFlags
	platform.add(f, "Platform of the image, default linux/arm64")
	entrypoint := f.String("entrypoint", "", "Override the image entrypoint")
	f.StringVarP(&o.workdir, "workdir", "w", "", "Working directory inside the container")
	f.StringVar(&o.workdir, "cwd", "", "Working directory inside the container")
	f.StringVarP(&o.user, "user", "u", "", "Container user or UID, optionally followed by :GROUP or :GID")
	f.StringVar(&o.pull, "pull", "missing", "Pull policy (always, missing or never)")
	env := f.StringArrayP("env", "e", nil, "Set NAME=VALUE or inherit NAME from the host (repeatable)")
	envFiles := f.StringArray("env-file", nil, "Read environment variables from a file (repeatable)")
	ports := f.StringArrayP("publish", "p", nil, "Publish [HOST_IP:]HOST_PORT:CONTAINER_PORT[/tcp|udp] (repeatable)")
	volumes := f.StringArrayP("volume", "v", nil, "Mount HOST_PATH or VOLUME_NAME at /CONTAINER_PATH[:ro|rw] (repeatable)")
	f.BoolVarP(&o.interactive, "interactive", "i", false, "Attach standard input")
	f.BoolVarP(&o.tty, "tty", "t", false, "Allocate a pseudo-terminal")
	f.Bool("rm", false, "Remove the container on exit (always applied)")
	f.Bool("remove", false, "Remove the container on exit (always applied)")
	for _, flag := range []string{"cwd", "entrypoint", "env-file", "pull", "remove", "user"} {
		_ = f.MarkHidden(flag)
	}
	f.Usage = func() {
		fmt.Fprintf(help, "Usage: %s run [OPTIONS] IMAGE [ARGUMENTS...]\n", name)
		f.PrintDefaults()
	}
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() == 0 {
		return o, errors.New("run requires an image")
	}
	if f.Changed("entrypoint") {
		o.entrypoint = []string{}
		if *entrypoint != "" {
			o.entrypoint = []string{*entrypoint}
		}
	}
	if o.workdir != "" && !path.IsAbs(o.workdir) {
		return o, errors.New("--workdir requires an absolute Linux path")
	}
	switch o.pull {
	case "always", "missing", "never":
	default:
		return o, fmt.Errorf("invalid --pull policy %q", o.pull)
	}
	var err error
	o.image, err = localReference(f.Arg(0))
	if err != nil {
		return o, err
	}
	o.command = f.Args()[1:]
	o.env, err = parseRunEnv(*envFiles, *env)
	if err != nil {
		return o, err
	}
	chosen, err := platform.get("linux/arm64")
	if err != nil {
		return o, err
	}
	o.platform = *chosen
	for _, s := range *ports {
		p, err := parsePort(s)
		if err != nil {
			return o, err
		}
		o.ports = append(o.ports, p)
	}
	targets := map[string]bool{}
	for _, s := range *volumes {
		v, err := parseVolume(s)
		if err != nil {
			return o, err
		}
		if targets[v.target] {
			return o, fmt.Errorf("duplicate mount target %s", v.target)
		}
		targets[v.target] = true
		o.volumes = append(o.volumes, v)
	}
	return o, nil
}

func parseRunEnv(files, flags []string) ([]string, error) {
	var env []string
	for _, file := range files {
		entries, err := kvfile.Parse(file, os.LookupEnv)
		if err != nil {
			return nil, err
		}
		env = append(env, entries...)
	}
	for _, entry := range flags {
		key, _, assigned := strings.Cut(entry, "=")
		if key == "" {
			return nil, errors.New("--env requires a variable name")
		}
		if !assigned {
			if value, ok := os.LookupEnv(key); ok {
				entry = key + "=" + value
			}
		}
		env = append(env, entry)
	}
	for _, entry := range env {
		if strings.IndexByte(entry, 0) >= 0 {
			return nil, errors.New("environment variable contains a NUL byte")
		}
	}
	return env, nil
}

func parsePort(s string) (publishedPort, error) {
	var p publishedPort
	addr, proto, ok := strings.Cut(s, "/")
	if !ok {
		proto = "tcp"
	}
	host, guest, ok := strings.Cut(addr, ":")
	ip := "0.0.0.0"
	if i := strings.LastIndexByte(addr, ':'); ok && i != len(host) {
		guest = addr[i+1:]
		var err error
		ip, host, err = net.SplitHostPort(addr[:i])
		if err != nil || net.ParseIP(ip) == nil {
			return p, fmt.Errorf("invalid host IP in --publish %q", s)
		}
	}
	h, err1 := strconv.ParseUint(host, 10, 16)
	g, err2 := strconv.ParseUint(guest, 10, 16)
	if !ok || h == 0 || g == 0 || err1 != nil || err2 != nil || (proto != "tcp" && proto != "udp") {
		return p, fmt.Errorf("invalid --publish %q, expected [IP:]HOST_PORT:CONTAINER_PORT[/tcp|udp]", s)
	}
	return publishedPort{proto, net.JoinHostPort(ip, strconv.FormatUint(h, 10)), uint16(g)}, nil
}

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

func parseVolume(s string) (volume, error) {
	var v volume
	spec := s
	if strings.HasSuffix(spec, ":ro") || strings.HasSuffix(spec, ":rw") {
		v.readonly = strings.HasSuffix(spec, ":ro")
		spec = spec[:len(spec)-3]
	}
	i := strings.LastIndexByte(spec, ':')
	if i <= 0 || !path.IsAbs(spec[i+1:]) {
		return v, fmt.Errorf("invalid --volume %q, expected SOURCE:/DEST[:ro|rw]", s)
	}
	v.source, v.target = spec[:i], path.Clean(spec[i+1:])
	if v.target == "/" {
		return v, errors.New("cannot mount a volume over the container root")
	}
	v.named = volumeName.MatchString(v.source) && filepath.IsLocal(v.source)
	if !v.named && !filepath.IsAbs(v.source) && v.source != "." && v.source != ".." && !strings.HasPrefix(v.source, "."+string(os.PathSeparator)) && !strings.HasPrefix(v.source, ".."+string(os.PathSeparator)) && !strings.HasPrefix(v.source, "./") && !strings.HasPrefix(v.source, "../") {
		return v, fmt.Errorf("invalid volume source %q, use a name or a host path", v.source)
	}
	return v, nil
}
