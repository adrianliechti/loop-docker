# loop-docker

Build and run Linux containers on macOS, Windows, and Linux using Docker CLI syntax. BuildKit and the Linux guest are embedded.

## Quick start

Install from this checkout with Go 1.26 or newer and put your Go bin directory on `PATH`.

```sh
go install .
loop-docker run --rm -it alpine
```

From an app directory containing a `Dockerfile`, build and run the image.

```sh
loop-docker build -t myapp:dev .
loop-docker run --rm myapp:dev
```

Builds, runs, and pulls default to `linux/arm64`. Use `--platform linux/amd64` for AMD64. Containers run in the foreground and are removed on exit.

## Registry and archives

To publish a multi-platform image, use a registry and repository you can write to.

```sh
loop-docker login registry.example.com -u USERNAME
loop-docker build --platform linux/arm64,linux/amd64 -t registry.example.com/team/myapp:dev --push .
```

The CLI uses Docker registry credentials from `~/.docker` or `DOCKER_CONFIG`. For offline transfer, save and load a local image.

```sh
loop-docker save -o myapp.tar myapp:dev
loop-docker load -i myapp.tar
```

Use `loop-docker COMMAND --help` for common options. Set `LOOP_DOCKER_HOME` to change the local storage directory from `~/.loop/docker`.

## Development

To embed the CLI, import `github.com/adrianliechti/loop-docker/cli` and call `(cli.Command{Name: "mytool docker"}).Run(ctx, args)`.

Run `go test ./...` for unit tests, or set `LOOP_DOCKER_TEST_GUEST=1` to include guest tests. Use `task guest:build` to rebuild the embedded guest.
