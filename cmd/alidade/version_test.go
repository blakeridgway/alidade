package main

import (
	"bytes"
	"testing"
)

func TestVersionString(t *testing.T) {
	restoreVersion(t)
	version, commit, date = "v1.2.3", "abc1234", "2026-12-15T00:00:00Z"

	want := "alidade v1.2.3 (commit abc1234, built 2026-12-15T00:00:00Z)"
	if got := versionString(); got != want {
		t.Fatalf("versionString() = %q, want %q", got, want)
	}
}

func TestVersionCommand(t *testing.T) {
	restoreVersion(t)
	version, commit, date = "v1.2.3", "abc1234", "2026-12-15T00:00:00Z"

	cmd := newVersionCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("version command: %v", err)
	}

	want := "alidade v1.2.3 (commit abc1234, built 2026-12-15T00:00:00Z)\n"
	if got := out.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func restoreVersion(t *testing.T) {
	t.Helper()
	oldVersion, oldCommit, oldDate := version, commit, date
	t.Cleanup(func() {
		version, commit, date = oldVersion, oldCommit, oldDate
	})
}
