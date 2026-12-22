resource "netactuate_vpc_gateway_route" "example" {
  vpc_id      = 12345
  destination = "192.168.60.0/24"
  next_hop    = "10.0.0.2"
  description = "Example static route"
}
