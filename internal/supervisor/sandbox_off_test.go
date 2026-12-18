package supervisor

import "os"

// These tests check this package, not the sandbox, and many run commands outside a session's folders or
// without a session. They run without the sandbox unless URUMI_SANDBOX is set. The sandbox's own tests,
// and the pack tests that CI runs with the sandbox on, check it.
func init() {
	if _, set := os.LookupEnv("URUMI_SANDBOX"); !set {
		_ = os.Setenv("URUMI_SANDBOX", "off")
	}
}
