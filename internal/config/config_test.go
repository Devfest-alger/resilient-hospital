package config

import (
	"path/filepath"
	"strings"
	"testing"
)

const gateway = `hospital: B
departments: [maternity]
gateway: true
listen: ":8080"
data: /tmp/b
network: network.yaml
`

const department = `hospital: A
departments: [maternity]
gateway: false
listen: ":8080"
data: /tmp/a
siblings:
  gateway: { url: "https://a-gateway:8443", fingerprint: "sha256:abababababababababababababababababababababababababababababababab" }
`

func TestValid(t *testing.T) {
	for _, in := range []string{gateway, department} {
		if _, err := Parse([]byte(in)); err != nil {
			t.Errorf("Parse: %v\n%s", err, in)
		}
	}
}

func TestInvalid(t *testing.T) {
	tests := []struct{ name, base, old, new, want string }{
		{"empty", "", "", "", "empty"},
		{"not yaml", "{", "", "", "yaml"},
		{"unknown field", gateway, "data:", "dta:", "dta not found"},
		{"two documents", gateway, "hospital: B", "hospital: B\n---\nhospital: C", "exactly one"},
		{"no hospital", gateway, "hospital: B\n", "", "hospital:"},
		{"hostile hospital", gateway, "hospital: B", `hospital: "../B"`, "hospital:"},
		{"no listen", gateway, "listen: \":8080\"\n", "", "listen:"},
		{"no port", gateway, ":8080", "8080", "listen:"},
		{"port zero", gateway, ":8080", ":0", "listen:"},
		{"port too big", gateway, ":8080", ":70000", "listen:"},
		{"no data", gateway, "data: /tmp/b\n", "", "data:"},
		{"unknown department", gateway, "[maternity]", "[kitchen]", "kitchen"},
		{"department twice", gateway, "[maternity]", "[maternity, maternity]", "twice"},
		{"gateway without network", gateway, "network: network.yaml\n", "", "network:"},
		{"network on department", department, "data:", "network: n.yaml\ndata:", "network:"},
		{"two gateways", department, "gateway: false", "gateway: true\nnetwork: n.yaml", "this node is the gateway"},
		{"no department", department, "[maternity]", "[]", "exactly one department"},
		{"two departments on a department node", department, "[maternity]", "[maternity, pharmacy]", "exactly one department"},
		{"no gateway sibling", department, "  gateway:", "  pharmacy:", `must list one named "gateway"`},
		{"unknown sibling", department, "  gateway:", "  kitchen:", "unknown name"},
		{"sibling is self", department, "  gateway:", "  maternity:", "already runs"},
		{"plain http", department, "https:", "http:", "must be an https address"},
		{"no fingerprint", department, `"sha256:abababababababababababababababababababababababababababababababab"`, `""`, "fingerprint: required"},
		{"short fingerprint", department, `"sha256:abababababababababababababababababababababababababababababababab"`, `"sha256:abc"`, "64 lowercase hex"},
		{"fingerprint without prefix", department, `"sha256:`, `"`, "64 lowercase hex"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := tt.base
			if tt.old != "" {
				in = strings.Replace(in, tt.old, tt.new, 1)
				if in == tt.base {
					t.Fatal("the test changed nothing")
				}
			}
			_, err := Parse([]byte(in))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	for in, want := range map[string]string{gateway: "gateway", department: "maternity"} {
		c, err := Parse([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if c.Name() != want {
			t.Errorf("Name() = %q, want %q", c.Name(), want)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "none.yaml")); err == nil {
		t.Fatal("a missing file was accepted")
	}
}

func TestExample(t *testing.T) {
	if _, err := Load("../../configs/example.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestTLSSettings(t *testing.T) {
	base := "hospital: B\ndepartments: [admission]\ngateway: true\nlisten: \"127.0.0.1:8080\"\ndata: ./d\nnetwork: ./n.yaml\n"
	for name, extra := range map[string]string{
		"tls without key":          "tls:\n  cert: c.pem\n",
		"redirect without tls":     "redirect_listen: \"127.0.0.1:8081\"\n",
		"redirect with a bad port": "tls:\n  cert: c.pem\n  key: k.pem\nredirect_listen: \"127.0.0.1:99999\"\n",
	} {
		if _, err := Parse([]byte(base + extra)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := Parse([]byte(base + "tls:\n  cert: c.pem\n  key: k.pem\nredirect_listen: \"127.0.0.1:8081\"\n")); err != nil {
		t.Fatal(err)
	}
}
