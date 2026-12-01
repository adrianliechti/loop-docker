# timmy

Build and run Linux containers on macOS, Windows, and Linux from a single executable. BuildKit and the Linux guest are embedded. The commands follow Apple's [`container`](https://github.com/apple/container) CLI.

## Quick start

Install from this checkout with Go 1.26 or newer and put your Go bin directory on `PATH`.

```sh
go install .
timmy run --rm -it alpine
```

From an app directory containing a `Dockerfile` or `Containerfile`, build and run the image.

```sh
timmy build --tag myapp:dev
timmy run --rm myapp:dev
```

Builds, runs, and pulls default to `linux/arm64`. Use `--arch amd64` or `--platform linux/amd64` for AMD64. Containers run in the foreground and are removed on exit.

A container reaches what listens on the host's own loopback as `host.containers.internal`, for example a server on port 4242 at `http://host.containers.internal:4242`. `host.docker.internal` is another name for it.

## Images

`timmy image` manages the local images. `timmy i` is short for it.

```sh
timmy image pull alpine
timmy image list
timmy image tag alpine registry.example.com/team/base:v1
timmy image delete alpine
```

`image list --verbose` adds the platforms, age and size of each image, and `--format json` prints everything. `image delete` takes names, digests and IDs, or `--all`. It frees what no other image uses.

To publish a multi-platform image, use a registry and repository you can write to.

```sh
timmy registry login registry.example.com --username USERNAME
timmy build --platform linux/arm64,linux/amd64 --tag registry.example.com/team/myapp:dev --push
timmy image push registry.example.com/team/base:v1
```

The registry credentials are the ones of Docker, in `~/.docker` or `DOCKER_CONFIG`. For offline transfer, save and load a local image.

```sh
timmy image save --output myapp.tar myapp:dev
timmy image load --input myapp.tar
```

Use `timmy COMMAND --help` for the options. Set `TIMMY_HOME` to change the local storage directory from `~/.timmy`.

## Compose

`timmy compose run` runs the services of a Compose file in the foreground, each in a guest of its own, and prints their output with the name of the service. It builds or pulls the images that are missing first.

```sh
timmy compose run
timmy compose run --build web
timmy compose run --exit-code-from tests
```

Press Ctrl-C to stop the services. Each gets its `stop_signal` and its `stop_grace_period`, by default ten seconds, to exit. Press Ctrl-C again to end at once.

`compose build`, `compose pull` and `compose images` build, pull and list the images of the services. `compose config` prints the Compose file as it is used. The files, `.env` and the options `--file`, `--project-name`, `--env-file` and `--profile` work as in Docker Compose.

A service reaches another by its name, on the TCP ports that the other one declares with `expose` or `ports`, or its image with `EXPOSE`. Each service has an address of its own, so several can use the same port.

```yaml
services:
  db:
    image: postgres:17
    environment:
      POSTGRES_PASSWORD: example
    volumes:
      - data:/var/lib/postgresql/data
  app:
    build: .
    depends_on: [db]
    restart: on-failure
    environment:
      DATABASE_URL: postgres://postgres:example@db:5432/postgres
    ports:
      - "8080:8080"
volumes:
  data:
```

A service finds its `configs` and `secrets` as files that it can read but not change: a config at `/NAME` and a secret at `/run/secrets/NAME`, unless it names another `target`.

```yaml
services:
  app:
    build: .
    configs:
      - source: settings
        target: /etc/app/settings.ini
    secrets:
      - token
configs:
  settings:
    content: |
      debug=${DEBUG:-false}
secrets:
  token:
    environment: API_TOKEN
```

One with `content`, or with the value of a variable named by `environment`, belongs to the user of the container and can be read by all, unless the service gives it a `uid`, `gid` or `mode`. It is kept in memory and never written to a disk. One from a `file` is mounted from the host and keeps the mode that it has there. Variables are replaced in `content` as in the rest of the Compose file, and `$$` is a dollar sign.

What differs from Docker Compose:

- There is no detached mode, and no command to list, stop or enter the services of a running project.
- Services share no network. Only the TCP ports that a service declares are forwarded to it from the others, and no UDP.
- A connection to a declared port of a service that does not listen yet is accepted and then closed, instead of refused.
- Health checks do not run. A service that waits for another to be healthy starts as soon as that one has started.
- Each service runs once: `scale` and `deploy` are ignored, as are `network_mode`, `privileged`, `cap_add` and `devices`.
- A config or secret that is `external` or has a driver is an error, and the `secrets` of a build are ignored.

Named volumes are directories below `volumes` in the storage directory, named after the project and the volume. On the host their files belong to you. The owner that a container gives a file holds for as long as `timmy` runs: an image that takes ownership of its data directory when it starts, as `postgres` does, keeps its data in a volume, and takes ownership again the next time.

## Development

Timmy mounts its own Alpine guest on the kernel embedded by Roomette. Timmy pulls OCI images, BuildKit builds them, and `crun` starts their processes. Roomette’s kernel picks the guest CPU from each program’s ELF header, so `linux/arm64` and `linux/amd64` images run on its AArch64 and x86-64 CPUs without an emulator in the guest. x86-64 support is experimental in Roomette and covers baseline and v2 programs, not those that require the full v3 or v4 level.

Run `task roomette:local` to build `./timmy` with the Roomette module in your Go workspace. For a new workspace, put the checkout in `../roomette`. The local Go workspace also applies to `go build` and `go test`. Use `task roomette:download` to update and build the published module, or `GOWORK=off` for an individual command.

Set `ROOMETTE_KERNEL` to load a specific kernel file, `ROOMETTE_DIR` to load it from a Roomette checkout, or `ROOMETTE_DISTRO` to supply a guest root disk.

To embed the CLI, import `github.com/adrianliechti/timmy/cli` and call `(cli.Command{Name: "mytool container"}).Run(ctx, args)`.

Run `go test ./...` for unit tests, or set `TIMMY_TEST_GUEST=1` to include guest tests. Use `task guest:build` to rebuild the embedded guest.
