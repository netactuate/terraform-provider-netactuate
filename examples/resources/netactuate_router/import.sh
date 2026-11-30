# With an import block, generated config (terraform plan -generate-config-out) writes both location and location_id and neither plan nor package_id: keep one of location/location_id and add plan or package_id before planning.
terraform import netactuate_router.example 12345
