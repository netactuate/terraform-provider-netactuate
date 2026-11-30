package netactuate

import (
	"fmt"
	"strings"
	"testing"
)

// testAccEndpointEnv lists the variables an acceptance run must set so the
// provider and the check clients never fall back to the default production
// API URLs (gona.BaseEndpoint and gona.V3BaseEndpoint).
var testAccEndpointEnv = []string{"NETACTUATE_API_URL", "NETACTUATE_API_URL_V3"}

// testAccEndpointEnvError returns an error naming every unset endpoint
// variable, or nil when all are set. It lives outside the acctest build tag so
// plain `go test ./...` covers it.
func testAccEndpointEnvError(getenv func(string) string) error {
	var missing []string
	for _, name := range testAccEndpointEnv {
		if strings.TrimSpace(getenv(name)) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%s must be set before NetActuate acceptance tests run, so they never fall back to the default production API URL", strings.Join(missing, " and "))
}

func TestEndpointEnvGuard(t *testing.T) {
	env := func(vals map[string]string) func(string) string {
		return func(k string) string { return vals[k] }
	}
	cases := []struct {
		name    string
		vals    map[string]string
		missing []string
	}{
		{"both set", map[string]string{"NETACTUATE_API_URL": "https://vapi2.eng1.example/api/", "NETACTUATE_API_URL_V3": "https://vapi3.eng1.example"}, nil},
		{"v3 unset", map[string]string{"NETACTUATE_API_URL": "https://vapi2.eng1.example/api/"}, []string{"NETACTUATE_API_URL_V3"}},
		{"v2 unset", map[string]string{"NETACTUATE_API_URL_V3": "https://vapi3.eng1.example"}, []string{"NETACTUATE_API_URL"}},
		{"both unset", map[string]string{}, []string{"NETACTUATE_API_URL", "NETACTUATE_API_URL_V3"}},
		{"blank counts as unset", map[string]string{"NETACTUATE_API_URL": " ", "NETACTUATE_API_URL_V3": "https://vapi3.eng1.example"}, []string{"NETACTUATE_API_URL"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := testAccEndpointEnvError(env(tc.vals))
			if len(tc.missing) == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected an error naming %v", tc.missing)
			}
			for _, name := range tc.missing {
				if !strings.Contains(err.Error(), name) {
					t.Fatalf("error %q does not name %s", err, name)
				}
			}
			if !strings.Contains(err.Error(), "production") {
				t.Fatalf("error %q does not explain the production fallback", err)
			}
		})
	}
}
