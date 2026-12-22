package netactuate

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func storageCapacityCustomizeDiff(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
	if d.Id() == "" || !d.HasChange("capacity") {
		return nil
	}
	if err := d.SetNewComputed("total_capacity_gb"); err != nil {
		return err
	}
	if !d.NewValueKnown("capacity") || d.Get("enable_auto_scaling") == true {
		return nil
	}
	if d.HasChange("location") || d.HasChange("location_id") {
		return nil
	}
	old, next := d.GetChange("capacity")
	if next.(int) < old.(int) {
		return fmt.Errorf("capacity can't be reduced from %d GB to %d GB", old.(int), next.(int))
	}
	return nil
}

func setStorageCapacity(capacity gona.V3Capacity, d *schema.ResourceData, diags *diag.Diagnostics) {
	if capacity.RequestedGB != nil {
		setValue("capacity", *capacity.RequestedGB, d, diags)
	} else if !capacity.AutoScaling {
		setValue("capacity", capacity.TotalGB, d, diags)
	}
}
