resource "netactuate_router" "example" {
  name        = "edge"
  description = "Edge router"
  location    = "SJC"
  plan        = "VR2x2x25"
}
