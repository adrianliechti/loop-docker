package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/adrianliechti/loop-docker/cli"
)

func TestEmbeddedCommandHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cmd := cli.Command{Name: "mytool docker", Stdout: &stdout, Stderr: &stderr}
	for _, tc := range []struct {
		args  []string
		usage string
	}{
		{[]string{"help"}, "mytool docker build"},
		{[]string{"build", "--help"}, "mytool docker build"},
		{[]string{"run", "--help"}, "mytool docker run"},
		{[]string{"login", "--help"}, "mytool docker login"},
		{[]string{"push", "--help"}, "mytool docker push"},
		{[]string{"container", "run", "--help"}, "mytool docker container run"},
		{[]string{"image", "build", "--help"}, "mytool docker image build"},
		{[]string{"builder", "build", "--help"}, "mytool docker builder build"},
		{[]string{"buildx", "build", "--help"}, "mytool docker buildx build"},
		{[]string{"buildx", "b", "--help"}, "mytool docker buildx build"},
	} {
		stdout.Reset()
		if err := cmd.Run(t.Context(), tc.args); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), tc.usage) || strings.Contains(stdout.String(), "loop-docker ") || stderr.Len() != 0 {
			t.Errorf("help for %v: stdout %q, stderr %q", tc.args, &stdout, &stderr)
		}
	}
	stdout.Reset()
	if err := cmd.Run(t.Context(), []string{"unknown"}); err == nil || !strings.Contains(err.Error(), "mytool docker") {
		t.Errorf("unexpected error: %v", err)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Error("expected the error to be returned to the parent")
	}
}
