package cli

import (
	"bytes"
	"strings"
	"testing"
)

func helpOutput(t *testing.T, args ...string) string {
	t.Helper()
	root := newRoot()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(args)
	_ = root.Execute()
	return buf.String()
}

func TestRootHelpPointsToDownloadOptions(t *testing.T) {
	out := helpOutput(t, "--help")
	for _, want := range []string{"Common workflows", "wiki download --top 10000", "wiki download --help", "terminal UI"} {
		if !strings.Contains(out, want) {
			t.Errorf("root help does not contain %q:\n%s", want, out)
		}
	}
}

func TestDownloadHelp(t *testing.T) {
	out := helpOutput(t, "download", "--help")
	for _, want := range []string{
		"Fetch monthly pageview rankings",
		"resumed",
		"wiki download --top 10000 --months 60",
		"--top int",
		"--months int",
		"--jobs int",
		"--refresh",
		"--progress string",
		"--media string",
		"--preset string",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("download help does not contain %q:\n%s", want, out)
		}
	}
}

func TestFetchHelp(t *testing.T) {
	out := helpOutput(t, "fetch", "--help")
	for _, want := range []string{"cached result list", "--offline", "--first", "--all"} {
		if !strings.Contains(out, want) {
			t.Errorf("fetch help does not contain %q:\n%s", want, out)
		}
	}
}
