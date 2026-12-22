//go:build acctest

package netactuate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/netactuate/gona/gona"
)

func TestAccVPCGatewayRoute(t *testing.T) {
	drop2AccPrecheck(t, false)
	fixture := drop2AccFixture(t, testAccName("gateway-route"), "vpc_attachment")
	fixture = strings.ReplaceAll(fixture, ".example.invalid", ".example.com")
	config := func(destination, description string) string {
		field := ""
		if description != "" {
			field = fmt.Sprintf("description = %q", description)
		}
		return fixture + fmt.Sprintf(`
resource "netactuate_vpc_gateway_route" "test" {
 vpc_id = netactuate_vpc.test.vpc_id
 destination = %q
 next_hop = element(split("/", netactuate_server.router.private_ip), 0)
 %s
}
`, destination, field)
	}
	address := "netactuate_vpc_gateway_route.test"
	var first, current string
	var vpc, oldRoute, route int
	check := func(replaced bool) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			rs := s.RootModule().Resources[address]
			if rs == nil {
				return fmt.Errorf("route missing from state")
			}
			current = rs.Primary.ID
			if first == "" {
				first = current
				_, err := fmt.Sscanf(first, "%d/%d", &vpc, &oldRoute)
				if err != nil {
					return err
				}
			}
			if (current != first) != replaced {
				return fmt.Errorf("unexpected route ID %s, original %s", current, first)
			}
			if _, err := fmt.Sscanf(current, "%d/%d", &vpc, &route); err != nil {
				return err
			}
			if replaced {
				_, err := testAccClients().V3.GetVPCGatewayRoute(vpc, oldRoute)
				if !gona.IsV3NotFound(err) {
					return fmt.Errorf("replaced route still exists: %v", err)
				}
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		PreCheck: func() { drop2AccPrecheck(t, false) }, ProviderFactories: testAccProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, id := range []int{oldRoute, route} {
				if id == 0 {
					continue
				}
				_, err := testAccClients().V3.GetVPCGatewayRoute(vpc, id)
				if !gona.IsV3NotFound(err) {
					return fmt.Errorf("destroyed route %d still exists: %v", id, err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config("192.168.60.0/24", "example"), Check: check(false)},
			{Config: config("192.168.60.0/24", "example"), PlanOnly: true, ExpectNonEmptyPlan: false},
			{Config: config("192.168.60.0/24", "changed"), Check: check(false)},
			{Config: config("192.168.60.0/24", ""), Check: resource.ComposeTestCheckFunc(check(false), resource.TestCheckResourceAttr(address, "description", ""))},
			{ResourceName: address, ImportState: true, ImportStateVerify: true},
			{Config: config("192.168.61.0/24", ""), Check: check(true)},
		},
	})
}
