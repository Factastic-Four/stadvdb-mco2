package harness

import (
	"fmt"
	"time"

	"stadvdb-mco2/internal/config"
)

var Roles = []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}

type Env struct {
	CentralURL string
	Frag2URL   string
	Frag3URL   string
	Client     *Client
	Crash      Controller
	CountWait  time.Duration
}

func (e Env) URL(role string) (string, error) {
	var nodeURL string
	switch role {
	case config.RoleCentral:
		nodeURL = e.CentralURL
	case config.RoleFrag2:
		nodeURL = e.Frag2URL
	case config.RoleFrag3:
		nodeURL = e.Frag3URL
	default:
		return "", fmt.Errorf("unknown role %q: use central, frag2 or frag3", role)
	}
	if nodeURL == "" {
		return "", fmt.Errorf("no URL configured for %s", role)
	}
	return nodeURL, nil
}
