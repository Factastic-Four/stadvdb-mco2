package api

import (
	"net/http"
	"strings"
	"testing"

	"stadvdb-mco2/internal/config"
)

func newReadsAPI(t *testing.T) *Server {
	t.Helper()
	return newPagesAPI(t, config.Config{DefaultIsolation: "RR"}, &fakeLister{}, nil).WithStore(&fakeStore{})
}

func TestGivenNoReadsParameter_WhenReading_ThenTheAnswerKeepsTheOldShape(t *testing.T) {
	for _, query := range []string{"", "?reads=1", "?hold_ms=0"} {
		rec := send(newReadsAPI(t).Handler(), "POST", "/api/trips/5/read"+query, "")
		body := decode(t, rec)
		if _, present := body["reads"]; rec.Code != http.StatusOK || present || body["trip"] == nil {
			t.Errorf("%q: got %d %s, want a trip and no reads field", query, rec.Code, rec.Body.String())
		}
	}
}

func TestGivenReadsTwo_WhenReading_ThenBothReadsComeBackAndTripIsTheSecond(t *testing.T) {
	rec := send(newReadsAPI(t).Handler(), "POST", "/api/trips/5/read?reads=2", "")
	body := decode(t, rec)
	reads, _ := body["reads"].([]any)
	if rec.Code != http.StatusOK || len(reads) != 2 {
		t.Fatalf("got %d %s, want two reads", rec.Code, rec.Body.String())
	}
	first, second := reads[0].(map[string]any), reads[1].(map[string]any)
	trip := body["trip"].(map[string]any)
	if first["version"] != 1.0 || second["version"] != 2.0 || trip["version"] != 2.0 || body["version"] != 2.0 {
		t.Errorf("got %s, want versions 1 then 2, with trip and version from the second", rec.Body.String())
	}
}

func TestGivenAnotherReadsValue_WhenReading_ThenBadRequest(t *testing.T) {
	for _, value := range []string{"0", "3", "two"} {
		rec := send(newReadsAPI(t).Handler(), "POST", "/api/trips/5/read?reads="+value, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "reads must be 1 or 2") {
			t.Errorf("reads=%s: got %d %s", value, rec.Code, rec.Body.String())
		}
	}
}
