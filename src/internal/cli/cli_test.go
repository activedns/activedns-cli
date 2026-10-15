package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{args: nil, code: exitUsage, stderr: "Usage: activedns"},
		{args: []string{"help"}, code: exitOK, stdout: "Usage: activedns"},
		{args: []string{"version"}, code: exitOK, stdout: "activedns dev"},
		{args: []string{"nope"}, code: exitUsage, stderr: `unknown command "nope"`},
		{args: []string{"query"}, code: exitUsage, stderr: "exactly one query"},
		{args: []string{"query", "-h"}, code: exitOK, stderr: "Usage: activedns query"},
		{args: []string{"combined", "extra"}, code: exitUsage, stderr: "takes no arguments"},
		{args: []string{"query", "-format", "domain,nope", "example.com"}, code: exitUsage, stderr: `unknown field "nope"`},
		{args: []string{"query", "-json", "-sep", ",", "example.com"}, code: exitUsage, stderr: "-json and -sep"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tt.args, &stdout, &stderr)
			if code != tt.code {
				t.Errorf("exit code %d, want %d (stderr: %s)", code, tt.code, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.stdout) {
				t.Errorf("stdout %q does not contain %q", stdout.String(), tt.stdout)
			}
			if !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tt.stderr)
			}
		})
	}
}

func TestToken(t *testing.T) {
	t.Setenv("ACTIVEDNS_TOKEN", "")
	if got := token(); got != publicToken {
		t.Errorf("without ACTIVEDNS_TOKEN: token() = %q, want the public token", got)
	}
	t.Setenv("ACTIVEDNS_TOKEN", "mine")
	if got := token(); got != "mine" {
		t.Errorf("with ACTIVEDNS_TOKEN: token() = %q, want %q", got, "mine")
	}
}
