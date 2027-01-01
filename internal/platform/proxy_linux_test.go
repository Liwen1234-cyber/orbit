//go:build linux

package platform

import (
	"fmt"
	"strings"
	"testing"
)

type mockGNOMEState struct {
	mode      string
	httpHost  string
	httpPort  int
	httpsHost string
	httpsPort int
	socksHost string
	socksPort int
	ignore    string
}

func withMockGNOME(t *testing.T, state *mockGNOMEState) *[]string {
	t.Helper()
	t.Setenv("ORBIT_APP_DIR", t.TempDir())
	origDetect := linuxDetectBackendFn
	origOut := linuxRunOutFn
	origRun := linuxRunFn
	t.Cleanup(func() {
		linuxDetectBackendFn = origDetect
		linuxRunOutFn = origOut
		linuxRunFn = origRun
	})

	var calls []string
	linuxDetectBackendFn = func() string { return "linux-gnome" }
	linuxRunOutFn = func(name string, args ...string) string {
		if name != "gsettings" || len(args) < 3 {
			return ""
		}
		switch args[1] + " " + args[2] {
		case "org.gnome.system.proxy mode":
			return fmt.Sprintf("'%s'", state.mode)
		case "org.gnome.system.proxy.http host":
			return fmt.Sprintf("'%s'", state.httpHost)
		case "org.gnome.system.proxy.http port":
			return fmt.Sprintf("%d", state.httpPort)
		case "org.gnome.system.proxy.https host":
			return fmt.Sprintf("'%s'", state.httpsHost)
		case "org.gnome.system.proxy.https port":
			return fmt.Sprintf("%d", state.httpsPort)
		case "org.gnome.system.proxy.socks host":
			return fmt.Sprintf("'%s'", state.socksHost)
		case "org.gnome.system.proxy.socks port":
			return fmt.Sprintf("%d", state.socksPort)
		case "org.gnome.system.proxy ignore-hosts":
			return state.ignore
		}
		return ""
	}
	linuxRunFn = func(name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "gsettings" && len(args) >= 4 && args[0] == "set" {
			switch args[1] + " " + args[2] {
			case "org.gnome.system.proxy mode":
				state.mode = args[3]
			case "org.gnome.system.proxy.http host":
				state.httpHost = args[3]
			case "org.gnome.system.proxy.http port":
				fmt.Sscanf(args[3], "%d", &state.httpPort)
			case "org.gnome.system.proxy.https host":
				state.httpsHost = args[3]
			case "org.gnome.system.proxy.https port":
				fmt.Sscanf(args[3], "%d", &state.httpsPort)
			case "org.gnome.system.proxy.socks host":
				state.socksHost = args[3]
			case "org.gnome.system.proxy.socks port":
				fmt.Sscanf(args[3], "%d", &state.socksPort)
			case "org.gnome.system.proxy ignore-hosts":
				state.ignore = args[3]
			}
		}
		return nil
	}
	return &calls
}

func TestLinuxSetSystemProxyRefusesExistingManualProxy(t *testing.T) {
	state := &mockGNOMEState{
		mode:     "manual",
		httpHost: "corp.proxy.local",
		httpPort: 8080,
	}
	calls := withMockGNOME(t, state)
	if _, err := SetSystemProxy(7891); err == nil {
		t.Fatal("expected SetSystemProxy to refuse existing non-local GNOME proxy")
	}
	if len(*calls) != 0 {
		t.Fatalf("expected zero gsettings writes on refusal, got %v", *calls)
	}
}

func TestLinuxSetSystemProxyRefusesAutoPAC(t *testing.T) {
	state := &mockGNOMEState{mode: "auto"}
	calls := withMockGNOME(t, state)
	if _, err := SetSystemProxy(7891); err == nil {
		t.Fatal("expected SetSystemProxy to refuse existing PAC mode")
	}
	if len(*calls) != 0 {
		t.Fatalf("expected zero gsettings writes on PAC refusal, got %v", *calls)
	}
}

func TestLinuxUnsetSkipsUserModifiedProxy(t *testing.T) {
	state := &mockGNOMEState{mode: "none"}
	calls := withMockGNOME(t, state)

	snap, err := SetSystemProxy(7891)
	if err != nil {
		t.Fatalf("SetSystemProxy: %v", err)
	}
	if snap.OwnedPort != 7891 {
		t.Fatalf("OwnedPort = %d, want 7891", snap.OwnedPort)
	}

	// Simulate user manually switching to their corporate proxy during session.
	state.mode = "manual"
	state.httpHost = "10.0.0.5"
	state.httpPort = 3128
	state.httpsHost = "10.0.0.5"
	state.httpsPort = 3128
	state.socksHost = ""
	state.socksPort = 0

	*calls = nil
	if err := UnsetSystemProxy(snap); err != nil {
		t.Fatalf("UnsetSystemProxy: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("must NOT overwrite user-modified GNOME proxy, got %v", *calls)
	}
}

func TestLinuxClearSystemProxyOwnership(t *testing.T) {
	state := &mockGNOMEState{
		mode:     "manual",
		httpHost: "127.0.0.1",
		httpPort: 7890,
	}
	calls := withMockGNOME(t, state)

	// Without ownership record, ClearSystemProxy must do nothing even for loopback.
	if err := ClearSystemProxy(); err != nil {
		t.Fatalf("ClearSystemProxy without owner: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("expected no writes without ownership record, got %v", *calls)
	}

	// With ownership record, ClearSystemProxy restores and removes the record.
	state.mode = "none"
	state.httpHost = ""
	state.httpPort = 0
	if _, err := SetSystemProxy(7891); err != nil {
		t.Fatalf("SetSystemProxy: %v", err)
	}
	*calls = nil
	if err := ClearSystemProxy(); err != nil {
		t.Fatalf("ClearSystemProxy with owner: %v", err)
	}
	if len(*calls) == 0 || state.mode != "none" {
		t.Fatalf("expected restore to none, got mode=%q calls=%v", state.mode, *calls)
	}
}

// A mid-apply failure must not strand a half-applied manual configuration:
// the just-captured baseline is restored directly and the ownership record is
// dropped, even though Unset's owned-port gate would refuse that state.
func TestLinuxSetSystemProxyPartialFailureRestoresBaseline(t *testing.T) {
	state := &mockGNOMEState{mode: "none"}
	withMockGNOME(t, state)

	origRun := linuxRunFn
	t.Cleanup(func() { linuxRunFn = origRun })
	failed := false
	linuxRunFn = func(name string, args ...string) error {
		// Fail the 5th write (org.gnome.system.proxy.https port) once.
		if !failed && name == "gsettings" && len(args) >= 4 &&
			args[1] == "org.gnome.system.proxy.https" && args[2] == "port" {
			failed = true
			return fmt.Errorf("simulated gsettings failure")
		}
		origRun(name, args...)
		return nil
	}

	_, err := SetSystemProxy(7891)
	if err == nil {
		t.Fatal("mid-apply failure must be reported")
	}
	if state.mode != "none" {
		t.Fatalf("mode must be restored to none, got %q", state.mode)
	}
	if state.httpHost != "" || state.httpPort != 0 || state.httpsHost != "" || state.httpsPort != 0 || state.socksHost != "" || state.socksPort != 0 {
		t.Fatalf("loopback leftovers must be restored to baseline: %+v", state)
	}
	if _, ok := loadLinuxProxyOwner(); ok {
		t.Fatal("ownership record must be dropped after rollback")
	}
}
