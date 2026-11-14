package envfile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadKeepsOnlyAssignments(t *testing.T) {
	path := writeFile(t, "\x23 comment\n\nA=1\n  B=two words  \nnot an assignment\nC=x=y\n")
	got := Load(path)
	want := []string{"A=1", "B=two words", "C=x=y"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestLoadMissingFileGivesNothing(t *testing.T) {
	if got := Load(filepath.Join(t.TempDir(), "nope")); got != nil {
		t.Errorf("got %v, want nil", got)
	}
}

func TestValue(t *testing.T) {
	pairs := []string{"DSN=user:pw@tcp(h)/db?x=1", "EMPTY="}
	if got := Value(pairs, "DSN", "fb"); got != "user:pw@tcp(h)/db?x=1" {
		t.Errorf("got %q", got)
	}
	if got := Value(pairs, "EMPTY", "fb"); got != "" {
		t.Errorf("an empty value is still a value, got %q", got)
	}
	if got := Value(pairs, "MISSING", "fb"); got != "fb" {
		t.Errorf("got %q, want the fallback", got)
	}
	if got := Value(pairs, "DS", "fb"); got != "fb" {
		t.Errorf("a key prefix must not match, got %q", got)
	}
}

func TestLookupPrefersTheEnvironment(t *testing.T) {
	t.Setenv("ENVFILE_TEST_KEY", "from-env")
	pairs := []string{"ENVFILE_TEST_KEY=from-file", "OTHER=x"}
	if got := Lookup(pairs, "ENVFILE_TEST_KEY", "fb"); got != "from-env" {
		t.Errorf("got %q, want from-env", got)
	}
	if got := Lookup(pairs, "OTHER", "fb"); got != "x" {
		t.Errorf("got %q, want x", got)
	}
	if got := Lookup(pairs, "MISSING_ENVFILE_KEY", "fb"); got != "fb" {
		t.Errorf("got %q, want fb", got)
	}
}

func TestSettingsFallsBackToTheExampleFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if got := Settings(); got != nil {
		t.Errorf("no files should give nothing, got %v", got)
	}
	if err := os.WriteFile(".env.example", []byte("A=example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Settings(); !reflect.DeepEqual(got, []string{"A=example"}) {
		t.Errorf("got %v", got)
	}
	if err := os.WriteFile(".env", []byte("A=real\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Settings(); !reflect.DeepEqual(got, []string{"A=real"}) {
		t.Errorf("a real .env should win, got %v", got)
	}
}

func TestValueStripsMatchingQuotes(t *testing.T) {
	pairs := []string{
		`A="x=1&y(2)?"`, "B='single'", `C="mismatched'`, `D="`, `E=""`, `F=plain"quote`,
	}
	want := map[string]string{
		"A": "x=1&y(2)?", "B": "single", "C": `"mismatched'`, "D": `"`, "E": "", "F": `plain"quote`,
	}
	for key, expected := range want {
		if got := Value(pairs, key, "fb"); got != expected {
			t.Errorf("%s: got %q, want %q", key, got, expected)
		}
	}
}
