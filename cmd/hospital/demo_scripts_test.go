package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResetOnlyDeletesDemoVolumesAfterSuccessfulStop(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "stop fails"}[failure], func(t *testing.T) {
			root := t.TempDir()
			demoDir := filepath.Join(root, "demo")
			bin := filepath.Join(root, "bin")
			for _, dir := range []string{demoDir, bin} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			reset, err := os.ReadFile("../../demo/reset.sh")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(demoDir, "reset.sh"), reset, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(demoDir, "up.sh"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			fake := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> \"$CALLS\"\nif [[ \"$1\" == compose && \"$FAIL_STOP\" == true ]]; then exit 42; fi\nexit 0\n"
			if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(root, "calls")
			cmd := exec.Command("bash", filepath.Join(demoDir, "reset.sh"))
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "CALLS="+log, "FAIL_STOP="+map[bool]string{true: "true", false: "false"}[failure])
			output, err := cmd.CombinedOutput()
			if failure && err == nil {
				t.Fatal("ignored failed stop")
			}
			if !failure && err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if failure && strings.Contains(string(calls), "volume ") {
				t.Fatal("deleted volumes after failed stop")
			}
			if strings.Contains(string(calls), "hospital-b-restored") || strings.Contains(string(calls), "volume ls") {
				t.Fatal("reset selected volumes outside the demo")
			}
			if !failure && strings.Count(string(calls), "volume rm ") != 12 {
				t.Fatalf("wrong volume count: %s", calls)
			}
		})
	}
}
