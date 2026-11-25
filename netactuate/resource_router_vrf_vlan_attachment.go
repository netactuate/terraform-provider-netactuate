package netactuate

import (
	"context"
	"fmt"
	"log"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/netactuate/gona/gona"
)

// Attachment states.
const (
	attachmentStateRequested        = "requested"
	attachmentStateAttaching        = "attaching"
	attachmentStateWaitingForRouter = "waiting-for-router"
	attachmentStateAttached         = "attached"
	attachmentStateFailed           = "failed"
	attachmentStateDetaching        = "detaching"
	attachmentStateDetached         = "detached"

	attachModeNextBoot = "next-boot"
)

// Poll timings for attachments. Variables so offline tests can shorten them.
var (
	attachmentPollInterval      = 10 * time.Second
	attachmentBindRetryInterval = 30 * time.Second
)

func resourceRouterVRFVLANAttachment() *schema.Resource {
	return &schema.Resource{
		Description: "Beta. The cloud router family is in beta: behaviour and schema may change. " +
			"Attaches one of your VLANs at the router's location to a cloud router VRF and binds it as an ethernet interface with the given address. " +
			"" +
			"The router must support live NIC attachment (attach_mode live). Otherwise create removes the attachment it made and fails; contact NetActuate support. " +
			"The attachment owns the interface it binds: don't also manage or import that interface as netactuate_router_vrf_interface. " +
			"Anything that uses the bound interface, such as a static route, must reference interface_id so that Terraform destroys it first. " +
			"Destroy deletes the bound interface, then detaches the VLAN. " +
			"After an import, customer_vlan_id stays unset in state and changes to it are ignored.",
		CreateContext: resourceRouterVRFVLANAttachmentCreate,
		ReadContext:   resourceRouterVRFVLANAttachmentRead,
		DeleteContext: resourceRouterVRFVLANAttachmentDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFVLANAttachmentImport,
		},
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Minute),
			Delete: schema.DefaultTimeout(20 * time.Minute),
		},
		Schema: map[string]*schema.Schema{
			"router_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the cloud router.",
			},
			"vrf_id": {
				Type:        schema.TypeInt,
				Required:    true,
				ForceNew:    true,
				Description: "The ID of the VRF.",
			},
			"customer_vlan_id": {
				Type:             schema.TypeInt,
				Required:         true,
				ForceNew:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.IntAtLeast(1)),
				DiffSuppressFunc: suppressImportedAttachmentVLANDiff,
				Description:      "The ID of your VLAN to attach. It must be at the router's location. On an imported attachment it stays unset in state and changes to it are ignored.",
			},
			"name": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(1, 255)),
				Description:      "The name of the attachment and of the interface it binds.",
			},
			"ipv4_cidr": {
				Type:             schema.TypeString,
				Required:         true,
				ForceNew:         true,
				ValidateDiagFunc: validateAttachmentIPv4CIDR,
				Description:      "The router's IPv4 address on the VLAN in CIDR notation (e.g., 192.0.2.1/24).",
			},
			"state": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The attachment state: requested, attaching, waiting-for-router, attached or failed.",
			},
			"failure_reason": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Why the attachment failed, when it has.",
			},
			"mac": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "The MAC address of the router's NIC on the VLAN.",
			},
			"attach_mode": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "How the NIC is attached: live or next-boot.",
			},
			"interface_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The ID of the VRF interface the attachment bound.",
			},
		},
	}
}

func validateAttachmentIPv4CIDR(v interface{}, p cty.Path) diag.Diagnostics {
	s, _ := v.(string)
	prefix, err := netip.ParsePrefix(s)
	if err != nil || !prefix.Addr().Is4() || prefix.Addr().Is4In6() {
		return diag.Diagnostics{diag.Diagnostic{
			Severity:      diag.Error,
			Summary:       "Invalid ipv4_cidr",
			Detail:        fmt.Sprintf("%q is not an IPv4 address in CIDR notation.", s),
			AttributePath: p,
		}}
	}
	return nil
}

func resourceRouterVRFVLANAttachmentCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return createRouterVRFVLANAttachment(ctx, d, m, lockRouter)
}

// createRouterVRFVLANAttachment is Create with the router lock as a parameter.
func createRouterVRFVLANAttachment(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)
	deadline := time.Now().Add(d.Timeout(schema.TimeoutCreate))

	req := gona.CreateRouterVRFAttachmentRequest{
		Kind:           "vlan",
		CustomerVLANID: d.Get("customer_vlan_id").(int),
		Name:           d.Get("name").(string),
		IPv4CIDR:       d.Get("ipv4_cidr").(string),
	}

	var attachmentID int
	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		resp, err := c.CreateRouterVRFAttachment(routerID, vrfID, req)
		if err != nil {
			return err
		}
		attachmentID = resp.AttachmentID
		d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, attachmentID))
		return nil
	}()
	if err != nil {
		return diag.FromErr(err)
	}

	needsHotplug, diags := waitForRouterVRFAttachment(ctx, c, lock, routerID, vrfID, attachmentID, deadline)
	if needsHotplug {
		return removeNextBootAttachment(ctx, c, lock, d, routerID, vrfID, attachmentID, deadline)
	}
	if diags.HasError() {
		return diags
	}

	return resourceRouterVRFVLANAttachmentRead(ctx, d, m)
}

// bindRefusedStatus matches a 4xx bind error.
var bindRefusedStatus = regexp.MustCompile(`^failed to bind attachment [^:]*: (API error on \S+ \S+: (HTTP|code) 4\d\d|failed to unmarshal response \(status 4\d\d\)|resource not found \(HTTP 4\d\d\))`)

// bindRefused reports whether a bind error is a 4xx refusal.
func bindRefused(err error) bool {
	return bindRefusedStatus.MatchString(err.Error())
}

// waitForRouterVRFAttachment waits for an attachment to attach, binding it once
// it is waiting for the router. needsHotplug reports an attachment that would
// attach only at the router's next boot.
func waitForRouterVRFAttachment(ctx context.Context, c *gona.V3Client, lock func(int) func(), routerID, vrfID, attachmentID int, deadline time.Time) (bool, diag.Diagnostics) {
	for {
		attachment, err := c.GetRouterVRFAttachment(routerID, vrfID, attachmentID)
		if err != nil {
			return false, diag.FromErr(err)
		}

		wait := attachmentPollInterval
		switch attachment.State {
		case attachmentStateAttached:
			return false, nil
		case attachmentStateFailed:
			return false, diag.Errorf("attachment %d on router %d VRF %d failed: %s", attachmentID, routerID, vrfID, attachmentFailureReason(attachment))
		case attachmentStateRequested, attachmentStateAttaching:
			if attachment.AttachMode != nil && *attachment.AttachMode == attachModeNextBoot {
				return true, nil
			}
		case attachmentStateWaitingForRouter:
			err := func() error {
				unlock := lock(routerID)
				defer unlock()
				return c.BindRouterVRFAttachment(routerID, vrfID, attachmentID)
			}()
			switch {
			case err == nil:
				return false, confirmRouterVRFAttachmentBound(c, routerID, vrfID, attachmentID, nil)
			case bindRefused(err) && strings.Contains(err.Error(), "No hardware ID matches"):
				log.Printf("[DEBUG] attachment %d on router %d: router has not adopted the NIC yet, retrying bind", attachmentID, routerID)
				wait = attachmentBindRetryInterval
			case bindRefused(err) && strings.Contains(err.Error(), "not ready to bind"):
			case bindRefused(err):
				return false, diag.FromErr(err)
			default:
				return false, confirmRouterVRFAttachmentBound(c, routerID, vrfID, attachmentID, err)
			}
		default:
			return false, diag.Errorf("attachment %d on router %d VRF %d is %s, expected it to attach", attachmentID, routerID, vrfID, attachment.State)
		}

		if time.Now().Add(wait).After(deadline) {
			return false, attachmentTimeoutError(attachmentID, routerID, vrfID, attachment.State)
		}
		select {
		case <-ctx.Done():
			return false, attachmentTimeoutError(attachmentID, routerID, vrfID, attachment.State)
		case <-time.After(wait):
		}
	}
}

// confirmRouterVRFAttachmentBound reads the attachment once after a bind.
func confirmRouterVRFAttachmentBound(c *gona.V3Client, routerID, vrfID, attachmentID int, bindErr error) diag.Diagnostics {
	attachment, err := c.GetRouterVRFAttachment(routerID, vrfID, attachmentID)
	if err != nil {
		return diag.FromErr(err)
	}
	if attachment.State == attachmentStateAttached {
		return nil
	}
	if bindErr != nil {
		return diag.Errorf("attachment %d on router %d VRF %d is %s after a bind whose outcome is unknown; it was not bound again. The interface may still appear on the router. Check the router before applying again: %s", attachmentID, routerID, vrfID, attachment.State, bindErr)
	}
	return diag.Errorf("attachment %d on router %d VRF %d is %s after the bind, expected attached", attachmentID, routerID, vrfID, attachment.State)
}

func attachmentTimeoutError(attachmentID, routerID, vrfID int, state string) diag.Diagnostics {
	return diag.Errorf("timed out waiting for attachment %d on router %d VRF %d: it is still %s", attachmentID, routerID, vrfID, state)
}

func resourceRouterVRFVLANAttachmentRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, attachmentID, err := parseRouterVRFVLANAttachmentID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	attachment, err := c.GetRouterVRFAttachment(routerID, vrfID, attachmentID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	if attachment.State == attachmentStateDetaching || attachment.State == attachmentStateDetached {
		log.Printf("[WARN] attachment %d on router %d VRF %d is %s, removing it from state", attachmentID, routerID, vrfID, attachment.State)
		d.SetId("")
		return nil
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("name", attachment.Name, d, &diags)
	setValue("ipv4_cidr", attachment.IPv4CIDR, d, &diags)
	setValue("state", attachment.State, d, &diags)
	setValue("failure_reason", nullableString(attachment.FailureReason), d, &diags)
	setValue("mac", nullableString(attachment.MAC), d, &diags)
	setValue("attach_mode", nullableString(attachment.AttachMode), d, &diags)
	setValue("interface_id", nullableInt(attachment.InterfaceID), d, &diags)

	if attachment.State == attachmentStateFailed {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  "VLAN attachment failed",
			Detail:   fmt.Sprintf("Attachment %d on router %d VRF %d failed: %s. Replace it (terraform apply -replace) or destroy it.", attachmentID, routerID, vrfID, attachmentFailureReason(attachment)),
		})
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, attachmentID))

	return diags
}

// resourceRouterVRFVLANAttachmentDelete deletes the bound interface, then detaches.
func resourceRouterVRFVLANAttachmentDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	return deleteRouterVRFVLANAttachment(ctx, d, m, lockRouter)
}

// deleteRouterVRFVLANAttachment is Delete with the router lock as a parameter.
func deleteRouterVRFVLANAttachment(ctx context.Context, d *schema.ResourceData, m interface{}, lock func(int) func()) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, attachmentID, err := parseRouterVRFVLANAttachmentID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	deadline := time.Now().Add(d.Timeout(schema.TimeoutDelete))
	interfaceID := d.Get("interface_id").(int)

	removed, diags := deleteRouterVRFAttachment(ctx, c, lock, routerID, vrfID, attachmentID, interfaceID, deadline)
	if removed {
		d.SetId("")
	}
	return diags
}

// deleteRouterVRFAttachment deletes the bound interface, detaches and waits for
// the detach. removed reports whether the attachment can leave state.
func deleteRouterVRFAttachment(ctx context.Context, c *gona.V3Client, lock func(int) func(), routerID, vrfID, attachmentID, interfaceID int, deadline time.Time) (bool, diag.Diagnostics) {
	if interfaceID != 0 {
		err := waitRouterLinkFree(ctx, routerLinkDelete{
			routerID: routerID,
			what:     fmt.Sprintf("interface %d of VLAN attachment %d on router %d VRF %d", interfaceID, attachmentID, routerID, vrfID),
			impact: func() (*gona.RouterLinkDeleteImpact, error) {
				return c.GetRouterVRFInterfaceDeleteImpact(routerID, vrfID, interfaceID)
			},
		}, deadline)
		if err != nil {
			return false, diag.FromErr(err)
		}
	}
	gone, err := requestRouterVRFAttachmentDetach(c, lock, routerID, vrfID, attachmentID, interfaceID)
	if err != nil {
		return false, diag.FromErr(err)
	}
	if gone {
		return true, nil
	}
	return waitForRouterVRFAttachmentDetach(ctx, c, routerID, vrfID, attachmentID, deadline)
}

// requestRouterVRFAttachmentDetach deletes the bound interface and requests the
// detach. gone reports an attachment that no longer exists.
func requestRouterVRFAttachmentDetach(c *gona.V3Client, lock func(int) func(), routerID, vrfID, attachmentID, interfaceID int) (bool, error) {
	gone := false
	err := func() error {
		unlock := lock(routerID)
		defer unlock()

		if interfaceID != 0 {
			if err := c.DeleteRouterVRFInterface(routerID, vrfID, interfaceID); err != nil && !gona.IsV3NotFound(err) {
				return err
			}
		}

		if err := c.DeleteRouterVRFAttachment(routerID, vrfID, attachmentID); err != nil {
			if gona.IsV3NotFound(err) {
				gone = true
				return nil
			}
			return err
		}
		return nil
	}()
	return gone, err
}

// waitForRouterVRFAttachmentDetach waits until the attachment is detached, gone
// or failed.
func waitForRouterVRFAttachmentDetach(ctx context.Context, c *gona.V3Client, routerID, vrfID, attachmentID int, deadline time.Time) (bool, diag.Diagnostics) {
	for {
		attachment, err := c.GetRouterVRFAttachment(routerID, vrfID, attachmentID)
		if err != nil {
			if gona.IsV3NotFound(err) {
				return true, nil
			}
			return false, diag.FromErr(err)
		}

		switch attachment.State {
		case attachmentStateDetached:
			return true, nil
		case attachmentStateFailed:
			return true, diag.Diagnostics{{
				Severity: diag.Warning,
				Summary:  "VLAN attachment detach failed",
				Detail:   fmt.Sprintf("Attachment %d on router %d VRF %d failed to detach: %s. Terraform removed it from state. Contact NetActuate support and quote attachment %d.", attachmentID, routerID, vrfID, attachmentFailureReason(attachment), attachmentID),
			}}
		}

		if time.Now().Add(attachmentPollInterval).After(deadline) {
			return false, diag.Errorf("timed out waiting for attachment %d on router %d VRF %d to detach: it is still %s", attachmentID, routerID, vrfID, attachment.State)
		}
		select {
		case <-ctx.Done():
			return false, diag.Errorf("timed out waiting for attachment %d on router %d VRF %d to detach: it is still %s", attachmentID, routerID, vrfID, attachment.State)
		case <-time.After(attachmentPollInterval):
		}
	}
}

// nextBootCleanupWait bounds the detach wait in removeNextBootAttachment.
var nextBootCleanupWait = 2 * time.Minute

// removeNextBootAttachment detaches an attachment that would attach only at the
// router's next boot and clears the id. If the detach request fails, it keeps
// the id.
func removeNextBootAttachment(ctx context.Context, c *gona.V3Client, lock func(int) func(), d *schema.ResourceData, routerID, vrfID, attachmentID int, deadline time.Time) diag.Diagnostics {
	hotplug := fmt.Sprintf("VLAN attachment %d can't be attached live to router %d", attachmentID, routerID)
	next := "Contact NetActuate support, then apply again."

	gone, err := requestRouterVRFAttachmentDetach(c, lock, routerID, vrfID, attachmentID, 0)
	if err != nil {
		return append(diag.Errorf("%s. Removing it failed, so it is kept in state: destroy it, contact NetActuate support, then apply again.", hotplug), diag.FromErr(err)...)
	}

	removed := gone
	var detachDiags diag.Diagnostics
	if !gone {
		if limit := time.Now().Add(nextBootCleanupWait); limit.Before(deadline) {
			deadline = limit
		}
		removed, detachDiags = waitForRouterVRFAttachmentDetach(ctx, c, routerID, vrfID, attachmentID, deadline)
	}
	d.SetId("")

	if removed {
		return append(diag.Errorf("%s. The attachment was removed. %s", hotplug, next), detachDiags...)
	}
	return diag.Errorf("%s. Removal was requested but had not finished (%s). %s", hotplug, diagSummaries(detachDiags), next)
}

func diagSummaries(diags diag.Diagnostics) string {
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		parts = append(parts, d.Summary)
	}
	return strings.Join(parts, "; ")
}

func resourceRouterVRFVLANAttachmentImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, attachmentID, err := parseRouterVRFVLANAttachmentID(d.Id())
	if err != nil {
		return nil, err
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, attachmentID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)

	return []*schema.ResourceData{d}, nil
}

// suppressImportedAttachmentVLANDiff suppresses customer_vlan_id diffs on an
// imported attachment.
func suppressImportedAttachmentVLANDiff(k, old, new string, d *schema.ResourceData) bool {
	if d == nil || d.Id() == "" {
		return false
	}
	oldVLAN, _ := d.GetChange("customer_vlan_id")
	return oldVLAN.(int) == 0
}

func parseRouterVRFVLANAttachmentID(id string) (int, int, int, error) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid attachment ID %q, expected \"routerId/vrfId/attachmentId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	attachmentID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid attachment_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, attachmentID, nil
}

func attachmentFailureReason(attachment *gona.RouterVRFAttachment) string {
	if attachment.FailureReason == nil || *attachment.FailureReason == "" {
		return "no reason given"
	}
	return *attachment.FailureReason
}
