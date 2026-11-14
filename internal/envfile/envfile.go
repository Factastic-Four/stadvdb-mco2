package envfile

import (
	"os"
	"strings"
)

const (
	envPath        = ".env"
	examplePath    = ".env.example"
	commentMarker  = "\x23"
	assignmentMark = "="
)

func Load(path string) []string {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pairs []string
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if isAssignment(line) {
			pairs = append(pairs, line)
		}
	}
	return pairs
}

func isAssignment(line string) bool {
	return line != "" && !strings.HasPrefix(line, commentMarker) &&
		strings.Contains(line, assignmentMark)
}

func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}

func Value(pairs []string, key, fallback string) string {
	for _, pair := range pairs {
		if value, found := strings.CutPrefix(pair, key+assignmentMark); found {
			return unquote(value)
		}
	}
	return fallback
}

func Lookup(pairs []string, key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return Value(pairs, key, fallback)
}

func Settings() []string {
	settings := Load(envPath)
	if len(settings) == 0 {
		settings = Load(examplePath)
	}
	return settings
}
