package remote

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	settingsFileName = "settings.json"
	envFileName      = ".env"
	serversKey       = "servers"
)

// ServerConfig is one entry under `servers` in `~/.config/pm2/settings.json`.
//
// APIKey holds the environment variable name (default `PM2_API_KEY_<NAME>`,
// e.g. `PM2_API_KEY_LIVA`) whose value is resolved from `~/.config/pm2/.env`
// (or the process environment), keeping credentials out of settings.json.
type ServerConfig struct {
	Name   string `json:"name,omitempty"`
	Host   string `json:"host"`
	Port   int    `json:"port,omitempty"`
	APIKey string `json:"api_key,omitempty"`
}

// DefaultAPIKeyEnv returns the canonical environment variable name for a
// server: `PM2_API_KEY_<UPPERCASE_NAME>` with non-alphanumeric characters
// replaced by underscores.
func DefaultAPIKeyEnv(name string) string {
	var b strings.Builder
	b.WriteString("PM2_API_KEY_")
	for _, r := range strings.ToUpper(strings.TrimSpace(name)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// EffectivePort returns Port when positive, otherwise DefaultPort (8505).
func (c ServerConfig) EffectivePort() int {
	if c.Port > 0 {
		return c.Port
	}
	return DefaultPort
}

// Addr returns the host:port dial address. If Host already contains a port,
// it is returned as-is.
func (c ServerConfig) Addr() string {
	h := strings.TrimSpace(c.Host)
	if h == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(h); err == nil {
		return h
	}
	return net.JoinHostPort(h, strconv.Itoa(c.EffectivePort()))
}

// EffectiveName returns the host's addressing key: Name if set, else the
// hostname portion of Host.
func (c ServerConfig) EffectiveName() string {
	if n := strings.TrimSpace(c.Name); n != "" {
		return n
	}
	h := strings.TrimSpace(c.Host)
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		return hostOnly
	}
	return h
}

// ResolveAPIKey resolves the environment variable name stored in c.APIKey
// (falling back to DefaultAPIKeyEnv) against the provided .env map first,
// then os.Getenv.
func (c ServerConfig) ResolveAPIKey(dotEnv map[string]string) string {
	keyName := normalizeEnvVarName(c.APIKey)
	if keyName == "" {
		if n := c.EffectiveName(); n != "" {
			keyName = DefaultAPIKeyEnv(n)
		}
	}
	if keyName == "" {
		return ""
	}
	if v, ok := dotEnv[keyName]; ok {
		return v
	}
	return os.Getenv(keyName)
}

func normalizeEnvVarName(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "${") && strings.HasSuffix(s, "}") {
		s = s[2 : len(s)-1]
	} else {
		s = strings.TrimPrefix(s, "$")
	}
	return strings.TrimSpace(s)
}

func settingsPath(homeDir string) string {
	return filepath.Join(homeDir, settingsFileName)
}

func envFilePath(homeDir string) string {
	return filepath.Join(homeDir, envFileName)
}

// LoadDotEnv parses KEY=VALUE lines from `<homeDir>/.env`. Missing files
// return an empty map and nil error.
func LoadDotEnv(homeDir string) (map[string]string, error) {
	f, err := os.Open(envFilePath(homeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			out[k] = v
		}
	}
	return out, scanner.Err()
}

// loadServerConfigs reads the `servers` list from `<homeDir>/settings.json`.
func loadServerConfigs(homeDir string) ([]ServerConfig, error) {
	data, err := os.ReadFile(settingsPath(homeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var doc struct {
		Servers []ServerConfig `json:"servers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return doc.Servers, nil
}

// saveServerConfigs updates only the `servers` key in `<homeDir>/settings.json`,
// preserving all other settings keys.
func saveServerConfigs(homeDir string, servers []ServerConfig) error {
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		return err
	}

	raw := make(map[string]any)
	if existing, err := os.ReadFile(settingsPath(homeDir)); err == nil && len(existing) > 0 {
		_ = json.Unmarshal(existing, &raw)
	}
	if servers == nil {
		servers = []ServerConfig{}
	}
	raw[serversKey] = servers

	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp := settingsPath(homeDir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, settingsPath(homeDir))
}
