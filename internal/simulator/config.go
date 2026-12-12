// Package simulator breaks the running demo hospitals on purpose and reports
// what happens, live (#120). It is for the demo only: it refuses to start
// unless its configuration says demo: true, and it listens on 127.0.0.1 only.
//
// It drives Podman with argument arrays, never a shell, and every name it
// acts on comes from the demo's own compose files.
package simulator

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"go.yaml.in/yaml/v3"
)

// Config is the simulator's own file. The hospitals' configuration is not
// changed: demo: true lives here.
type Config struct {
	// Demo must be true. Missing or false: the simulator does not start.
	Demo *bool `yaml:"demo"`
	// Listen is 127.0.0.1:port, nothing else.
	Listen string `yaml:"listen"`
	// Compose lists the demo's compose files, in the order of "make up".
	Compose []string `yaml:"compose"`
	// Actions is the file every action is appended to, for the report (#123).
	Actions string `yaml:"actions"`
	// Screens are the gateways' screens, read for their departments' status.
	Screens map[string]Screen `yaml:"screens"`
	// Page is the folder of the built simulation screen (story/dist, #121),
	// served at / beside the API. Empty: no page, the API alone.
	Page string `yaml:"page"`
}

// Screen is one hospital's screens on this computer.
type Screen struct {
	URL string `yaml:"url"`
	CA  string `yaml:"ca"`
}

var hospitalKey = regexp.MustCompile(`^[A-Z]$`)

// LoadConfig reads the file at path. Relative paths in it start from its folder.
func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	c, err := ParseConfig(raw, filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("invalid configuration %s:\n%w", path, err)
	}
	return c, nil
}

// ParseConfig decodes and checks a configuration. Unknown fields are errors.
func ParseConfig(raw []byte, dir string) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file is empty")
		}
		return nil, err
	}
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if c.Demo == nil || !*c.Demo {
		// Checked first and alone: nothing else matters on a real hospital.
		return nil, errors.New("demo: must be true. The simulator breaks hospitals on purpose and runs only in the demo")
	}
	if err := checkListen(c.Listen); err != nil {
		errs = append(errs, err)
	}
	if len(c.Compose) == 0 {
		bad("compose: required, the demo's compose files")
	}
	for i, p := range c.Compose {
		c.Compose[i] = resolve(dir, p)
	}
	if c.Actions == "" {
		bad("actions: required, the file the actions are logged to")
	} else {
		c.Actions = resolve(dir, c.Actions)
	}
	for h, s := range c.Screens {
		if !hospitalKey.MatchString(h) {
			bad("screens: %q is not a hospital letter", h)
		}
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || !loopbackHost(u.Hostname()) || u.Path != "" && u.Path != "/" {
			bad("screens.%s.url: %q must be https on 127.0.0.1 or localhost", h, s.URL)
		}
		if s.CA == "" {
			bad("screens.%s.ca: required, the hospital's authority", h)
		}
		s.CA = resolve(dir, s.CA)
		c.Screens[h] = s
	}
	if c.Page != "" {
		c.Page = resolve(dir, c.Page)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &c, nil
}

// checkListen allows 127.0.0.1 only: not localhost, which a hosts file can
// change, and not ::1, which the issue does not ask for.
func checkListen(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("listen: %q must be 127.0.0.1:port", listen)
	}
	// Port 0 picks a free port.
	if _, err := strconv.ParseUint(port, 10, 16); err != nil || host != "127.0.0.1" {
		return fmt.Errorf("listen: %q must be 127.0.0.1:port, on this computer only", listen)
	}
	return nil
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

func resolve(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}
