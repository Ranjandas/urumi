package sandbox_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Ranjandas/urumi/internal/sandbox"
)

func TestTheSandboxIsOnUnlessTurnedOff(t *testing.T) {
	for value, on := range map[string]bool{"": true, "on": true, "yes": true, "off": false, " OFF ": false} {
		t.Setenv(sandbox.EnvVar, value)
		if sandbox.Enabled() != on {
			t.Errorf("%s=%q: Enabled() = %v, want %v", sandbox.EnvVar, value, !on, on)
		}
	}
}

func TestStatusSaysWhenTheSandboxIsOffOrCannotRun(t *testing.T) {
	t.Setenv(sandbox.EnvVar, "off")
	if st := sandbox.CurrentStatus(); st.State != sandbox.StateOff || st.Reason != "" {
		t.Errorf("off: %+v", st)
	}
	if err := sandbox.CheckStart(); err != nil {
		t.Errorf("off: CheckStart() = %v", err)
	}
	if w := sandbox.Warning(); !strings.Contains(w, "WARNING") || !strings.Contains(w, "URUMI_SANDBOX=off") {
		t.Errorf("off: Warning() = %q", w)
	}

	t.Setenv(sandbox.EnvVar, "")
	defer sandbox.PretendUnavailableForTest(errors.New("this computer is too old."))()
	if st := sandbox.CurrentStatus(); st.State != sandbox.StateUnavailable || st.Reason != "this computer is too old." {
		t.Errorf("unavailable: %+v", st)
	}
	err := sandbox.CheckStart()
	if err == nil || !strings.Contains(err.Error(), "can't run on this computer: this computer is too old. Scenarios") || !strings.Contains(err.Error(), "URUMI_SANDBOX=off") {
		t.Errorf("unavailable: CheckStart() = %v", err)
	}
	if w := sandbox.Warning(); !strings.HasPrefix(w, "WARNING: Urumi's sandbox can't run") {
		t.Errorf("unavailable: Warning() = %q", w)
	}
}
