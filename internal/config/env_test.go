package config

import (
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/fragment"
)

func lookupFrom(settings map[string]string) func(string) string {
	return func(name string) string { return settings[name] }
}

func validSettings() map[string]string {
	return map[string]string{
		envNodeRole:    RoleFrag2,
		envDatabaseDSN: "dsn",
		envListenAddr:  ":8080",
	}
}

func TestGivenOnlyRequiredSettings_WhenLoading_ThenDefaultsFillEverythingElse(t *testing.T) {
	cfg, err := fromLookup(lookupFrom(validSettings()))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.NodeID != RoleFrag2 || cfg.DefaultIsolation != DefaultIsolationName {
		t.Errorf("got node id %q and isolation %q, want %q and %q",
			cfg.NodeID, cfg.DefaultIsolation, RoleFrag2, DefaultIsolationName)
	}
	if cfg.PeerTimeout != 2*time.Second || cfg.LockWait != 5*time.Second || cfg.RequestTimeout != 30*time.Second {
		t.Errorf("got timeouts %v, %v, %v, want 2s, 5s, 30s", cfg.PeerTimeout, cfg.LockWait, cfg.RequestTimeout)
	}
}

func TestGivenNodeIDSet_WhenLoading_ThenItIsKeptInsteadOfTheRole(t *testing.T) {
	settings := validSettings()
	settings[envNodeID] = "alpha"

	cfg, err := fromLookup(lookupFrom(settings))

	if err != nil || cfg.NodeID != "alpha" {
		t.Errorf("got node id %q, %v, want alpha", cfg.NodeID, err)
	}
}

func TestGivenSeveralMistakes_WhenLoading_ThenEveryOneIsReportedTogether(t *testing.T) {
	settings := map[string]string{
		envNodeRole:         "mars",
		envDefaultIsolation: "bogus",
		envPeerTimeoutMS:    "5",
		envLockWaitSeconds:  "abc",
	}

	_, err := fromLookup(lookupFrom(settings))

	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{
		envNodeRole, envDatabaseDSN, envListenAddr, envDefaultIsolation, envPeerTimeoutMS, envLockWaitSeconds,
	} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not mention %s", err, name)
		}
	}
}

func TestGivenOneMistake_WhenLoading_ThenTheMessageIsExactlyThatOneLine(t *testing.T) {
	cases := []struct {
		name    string
		setting string
		value   string
		want    string
	}{
		{"missing dsn", envDatabaseDSN, "", "DATABASE_DSN is required"},
		{"missing listen address", envListenAddr, "", "LISTEN_ADDR is required: set it in the node's env file"},
		{"bad role", envNodeRole, "mars", `NODE_ROLE must be central, frag2 or frag3 (got "mars")`},
		{"bad lock wait", envLockWaitSeconds, "0", `LOCK_WAIT_SECONDS must be an integer from 1 to 3600, got "0"`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			settings := validSettings()
			settings[testCase.setting] = testCase.value

			_, err := fromLookup(lookupFrom(settings))

			if err == nil || err.Error() != testCase.want {
				t.Errorf("got %v, want exactly %q", err, testCase.want)
			}
		})
	}
}

func TestGivenBoundsAndText_WhenParsingAnInteger_ThenOnlyWholeNumbersInRangePass(t *testing.T) {
	cases := []struct {
		text    string
		want    int
		wantErr bool
	}{
		{"1", 1, false}, {"10", 10, false}, {"5", 5, false},
		{"0", 0, true}, {"11", 0, true}, {"-1", 0, true}, {"1.5", 0, true}, {" 3", 0, true}, {"abc", 0, true}, {"", 0, true},
	}
	for _, testCase := range cases {
		got, err := parseBoundedInteger("SETTING", testCase.text, 1, 10)
		if got != testCase.want || (err != nil) != testCase.wantErr {
			t.Errorf("%q: got %d, %v; want %d, error %v", testCase.text, got, err, testCase.want, testCase.wantErr)
		}
	}
}

func TestGivenEmptyText_WhenParsingSeconds_ThenTheFallbackIsUsed(t *testing.T) {
	if got, err := ParseSeconds("SETTING", "", 7); err != nil || got != 7*time.Second {
		t.Errorf("got %v, %v, want 7s", got, err)
	}
}

func TestGivenRoleConstants_WhenComparing_ThenFragmentRolesComeFromTheFragmentPackage(t *testing.T) {
	if RoleFrag2 != fragment.Frag2 || RoleFrag3 != fragment.Frag3 {
		t.Errorf("roles %q and %q differ from fragment %q and %q",
			RoleFrag2, RoleFrag3, fragment.Frag2, fragment.Frag3)
	}
}
