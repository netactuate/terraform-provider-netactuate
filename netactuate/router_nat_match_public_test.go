package netactuate

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestRouterNATPublicInterfaceMatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resource *schema.Resource
	}{
		{"snat", resourceRouterVRFSNATRule()},
		{"dnat", resourceRouterVRFDNATRule()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			public := schema.TestResourceDataRaw(t, tc.resource.Schema, map[string]interface{}{"match_public_interface": true})
			if match := buildRouterNATMatch(public, nil); !match.IsPublicInterface {
				t.Fatal("the rule must be sent with isPublicInterface")
			}
		})
	}
}
