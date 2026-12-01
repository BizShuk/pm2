package process

import "testing"

func TestValidateNamespace(t *testing.T) {
	for _, ok := range []string{"Default", "Infra", "CI", "Local Dev", "K8s", "Test_CI", "Test_Local Dev"} {
		if err := ValidateNamespace(ok); err != nil {
			t.Errorf("ValidateNamespace(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "default", "ci", "Local dev", "In:fra", "a/b", "Infra-Prod", "Test_ci", "test_CI", "Test_"} {
		if ValidateNamespace(bad) == nil {
			t.Errorf("ValidateNamespace(%q) = nil, want error", bad)
		}
	}
}
