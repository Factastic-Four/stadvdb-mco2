package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"stadvdb-mco2/internal/config"
)

const (
	hostsFile        = "deploy/cloud/hosts.json"
	hostsExampleFile = "deploy/cloud/hosts.example.json"
)

var (
	cloudRoles = []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}
	safeName   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)
)

type cloudHost struct {
	Alias   string `json:"alias"`
	Role    string `json:"role"`
	Address string `json:"address"`
}

func (host cloudHost) label() string {
	return host.Alias + " " + host.Role
}

func parseHosts(content []byte) ([]cloudHost, error) {
	var hosts []cloudHost
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&hosts); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected text after the host list")
	}
	return orderByRole(hosts)
}

func orderByRole(hosts []cloudHost) ([]cloudHost, error) {
	if len(hosts) != len(cloudRoles) {
		return nil, fmt.Errorf("want %d hosts, got %d", len(cloudRoles), len(hosts))
	}
	ordered := make([]cloudHost, 0, len(cloudRoles))
	aliases := map[string]bool{}
	for _, role := range cloudRoles {
		index := slices.IndexFunc(hosts, func(host cloudHost) bool { return host.Role == role })
		if index < 0 {
			return nil, fmt.Errorf("no host has the role %q", role)
		}
		host := hosts[index]
		if err := checkHost(host); err != nil {
			return nil, fmt.Errorf("%s: %w", role, err)
		}
		if aliases[host.Alias] {
			return nil, fmt.Errorf("alias %q is used twice", host.Alias)
		}
		aliases[host.Alias] = true
		ordered = append(ordered, host)
	}
	return ordered, nil
}

func checkHost(host cloudHost) error {
	for _, field := range []struct{ name, value string }{
		{"alias", host.Alias}, {"address", host.Address},
	} {
		if !safeName.MatchString(field.value) || strings.Contains(field.value, placeholderMark) {
			return fmt.Errorf("%s %q is missing, a placeholder or has unsafe characters",
				field.name, field.value)
		}
	}
	return nil
}

func loadHosts(path string) ([]cloudHost, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w (copy %s to %s and fill it in)", err, hostsExampleFile, hostsFile)
	}
	hosts, err := parseHosts(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return hosts, nil
}
