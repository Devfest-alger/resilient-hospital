// Package config reads the file that starts one hospital node.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Departments lists every department name a node may run.
var Departments = []string{"admission", "maternity", "laboratory", "pharmacy", "radiology", "surgery"}

// gatewayName is the sibling name of the node that talks to other hospitals.
const gatewayName = "gateway"

var hospitalName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,31}$`)

// Config describes one node, as in the specs' shared contracts.
type Config struct {
	Hospital    string             `yaml:"hospital"`
	Departments []string           `yaml:"departments"`
	Gateway     bool               `yaml:"gateway"`
	Listen      string             `yaml:"listen"`
	Data        string             `yaml:"data"`
	Siblings    map[string]Sibling `yaml:"siblings"`
	Network     string             `yaml:"network"`
	// TLS makes the screens HTTPS. Without it only a loopback address is allowed.
	TLS *TLSFiles `yaml:"tls"`
	// RedirectListen is a plain HTTP port that only redirects to HTTPS.
	RedirectListen string `yaml:"redirect_listen"`
}

// TLSFiles are the node's certificate and key, made by `hospital https init`.
type TLSFiles struct {
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
}

// Sibling is another node of the same hospital.
type Sibling struct {
	URL         string `yaml:"url"`
	Fingerprint string `yaml:"fingerprint"`
}

// Load reads and checks the file at path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	c, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid configuration %s:\n%w", path, err)
	}
	return c, nil
}

// Parse decodes and checks a configuration. Unknown fields are errors, so a
// misspelled setting is never silently ignored.
func Parse(raw []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("the file must contain exactly one YAML document")
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// validate reports every problem at once.
func (c *Config) validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !hospitalName.MatchString(c.Hospital) {
		bad("hospital: %q must start with a letter and contain only letters, digits and hyphens (at most 32)", c.Hospital)
	}
	if c.Listen == "" {
		bad("listen: required, for example \":8080\"")
	} else if _, port, err := net.SplitHostPort(c.Listen); err != nil || !validPort(port) {
		bad("listen: %q must be host:port with a port from 1 to 65535", c.Listen)
	}
	if c.TLS != nil && (strings.TrimSpace(c.TLS.Cert) == "" || strings.TrimSpace(c.TLS.Key) == "") {
		bad("tls: both cert and key are required")
	}
	if c.RedirectListen != "" {
		if c.TLS == nil {
			bad("redirect_listen: needs tls, because it only redirects to HTTPS")
		} else if _, port, err := net.SplitHostPort(c.RedirectListen); err != nil || !validPort(port) {
			bad("redirect_listen: %q must be host:port with a port from 1 to 65535", c.RedirectListen)
		}
	}
	if strings.TrimSpace(c.Data) == "" {
		bad("data: required, the folder for this node's data")
	}

	seen := map[string]bool{}
	for _, d := range c.Departments {
		if !slices.Contains(Departments, d) {
			bad("departments: unknown department %q (known: %s)", d, strings.Join(Departments, ", "))
		} else if seen[d] {
			bad("departments: %q is listed twice", d)
		}
		seen[d] = true
	}

	_, hasGateway := c.Siblings[gatewayName]
	if c.Gateway {
		if c.Network == "" {
			bad("network: required on the gateway")
		}
		if hasGateway {
			bad("siblings: this node is the gateway, so no sibling can be")
		}
	} else {
		if len(c.Departments) == 0 {
			bad("departments: at least one is required when the node is not the gateway")
		}
		if c.Network != "" {
			bad("network: allowed on the gateway only")
		}
		if !hasGateway {
			bad("siblings: a node that is not the gateway must list one named %q", gatewayName)
		}
	}

	for name, s := range c.Siblings {
		if name != gatewayName && !slices.Contains(Departments, name) {
			bad("siblings: unknown name %q", name)
		}
		if slices.Contains(c.Departments, name) {
			bad("siblings: %q already runs on this node", name)
		}
		if u, err := url.Parse(s.URL); err != nil || u.Scheme != "https" || u.Hostname() == "" {
			bad("siblings.%s.url: %q must be an https address", name, s.URL)
		}
		if strings.TrimSpace(s.Fingerprint) == "" {
			bad("siblings.%s.fingerprint: required", name)
		}
	}
	return errors.Join(errs...)
}

func validPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0
}
