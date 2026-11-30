package netactuate

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/netactuate/gona/gona"
)

func resourceRouterVRFIPSecPeer() *schema.Resource {
	return &schema.Resource{
		Description:   "Beta. The cloud router family is in beta: behaviour and schema may change. Manages an IPsec peer in a cloud router VRF. Its delete waits for the BGP neighbours, static routes and NAT rules that use it to be destroyed, and fails naming any that remain. Give those `depends_on` to it so Terraform deletes them first.",
		CreateContext: resourceRouterVRFIPSecPeerCreate,
		ReadContext:   resourceRouterVRFIPSecPeerRead,
		UpdateContext: resourceRouterVRFIPSecPeerUpdate,
		DeleteContext: resourceRouterVRFIPSecPeerDelete,
		CustomizeDiff: func(ctx context.Context, diff *schema.ResourceDiff, meta interface{}) error {
			if !diff.NewValueKnown("do_initiate_connection") || !diff.NewValueKnown("peer_address") {
				return nil
			}
			if _, ok := diff.GetOk("peer_address"); !ok {
				return fmt.Errorf("peer_address is required: the API needs the remote peer's IPv4 address, and a passive router (do_initiate_connection = false) only accepts connections from that address")
			}
			return nil
		},
		Schema: map[string]*schema.Schema{
			"force_destroy": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Delete the BGP neighbours, static routes and NAT rules that use this IPsec peer along with it, instead of waiting for them to be destroyed. Use it for ones made outside this configuration; any this configuration manages are recreated on the next apply.",
			},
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
			"ipsec_peer_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "The IPSec peer ID.",
			},
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Name of the IPSec peer.",
			},
			"description": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Description of the IPSec peer.",
			},
			"remote_id": {
				Type:        schema.TypeString,
				Required:    true,
				Description: "Remote peer identifier (1-64 chars).",
			},
			"psk_secret": {
				Type:        schema.TypeString,
				Required:    true,
				Sensitive:   true,
				Description: "Pre-shared key (1-256 chars).",
			},
			"do_initiate_connection": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether to initiate or respond to connection.",
			},
			"peer_address": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Remote peer IPv4 address. Must be set in both modes. When do_initiate_connection is false (passive), the router accepts connections only from this address.",
			},
			"overlay_ipv4": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateIPSecPeerOverlayIPv4CIDR,
				Description:  "Overlay tunnel IPv4 CIDR.",
				AtLeastOneOf: []string{"overlay_ipv4", "overlay_ipv6"},
			},
			"overlay_ipv6": {
				Type:         schema.TypeString,
				Optional:     true,
				Description:  "Overlay tunnel IPv6 CIDR.",
				AtLeastOneOf: []string{"overlay_ipv4", "overlay_ipv6"},
			},
			"local_id": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Local router ID.",
			},
		},
		Importer: &schema.ResourceImporter{
			StateContext: resourceRouterVRFIPSecPeerImport,
		},
	}
}

func validateIPSecPeerOverlayIPv4CIDR(v interface{}, k string) (ws []string, es []error) {
	value := v.(string)

	ip, _, err := net.ParseCIDR(value)
	if err != nil || ip.To4() == nil {
		es = append(es, fmt.Errorf("%s must be a valid IPv4 CIDR", k))
		return ws, es
	}
	return ws, es
}

func buildIPSecPeerRequest(d *schema.ResourceData) gona.CreateRouterVRFIPSecPeerRequest {
	req := gona.CreateRouterVRFIPSecPeerRequest{
		Name:                 d.Get("name").(string),
		RemoteID:             d.Get("remote_id").(string),
		PSKSecret:            d.Get("psk_secret").(string),
		DoInitiateConnection: d.Get("do_initiate_connection").(bool),
	}

	if v, ok := d.GetOk("peer_address"); ok {
		req.PeerAddress = v.(string)
	}

	if v, ok := d.GetOk("description"); ok {
		desc := v.(string)
		req.Description = &desc
	}

	if v, ok := d.GetOk("overlay_ipv4"); ok {
		ipv4 := v.(string)
		req.OverlayNetwork.IPv4 = &ipv4
	}

	if v, ok := d.GetOk("overlay_ipv6"); ok {
		ipv6 := v.(string)
		req.OverlayNetwork.IPv6 = &ipv6
	}

	return req
}

func resourceRouterVRFIPSecPeerCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID := d.Get("router_id").(int)
	vrfID := d.Get("vrf_id").(int)

	unlock := lockRouter(routerID)
	defer unlock()

	req := buildIPSecPeerRequest(d)

	peer, err := c.CreateRouterVRFIPSecPeer(routerID, vrfID, req)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, peer.IPSecPeerID))

	return resourceRouterVRFIPSecPeerRead(ctx, d, m)
}

func resourceRouterVRFIPSecPeerRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, peerID, err := parseRouterVRFIPSecPeerImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	peer, err := c.GetRouterVRFIPSecPeer(routerID, vrfID, peerID)
	if err != nil {
		if gona.IsV3NotFound(err) {
			d.SetId("")
			return nil
		}
		return diag.FromErr(err)
	}

	var diags diag.Diagnostics

	setValue("router_id", routerID, d, &diags)
	setValue("vrf_id", vrfID, d, &diags)
	setValue("ipsec_peer_id", peer.IPSecPeerID, d, &diags)
	setValue("name", peer.Name, d, &diags)
	setValue("description", peer.Description, d, &diags)
	setValue("remote_id", peer.RemoteID, d, &diags)
	setValue("psk_secret", peer.PSKSecret, d, &diags)
	setValue("do_initiate_connection", peer.DoInitiateConnection, d, &diags)
	setValue("peer_address", peer.PeerAddress, d, &diags)
	setValue("local_id", peer.LocalID, d, &diags)
	setValue("overlay_ipv4", peer.OverlayNetwork.IPv4, d, &diags)
	setValue("overlay_ipv6", peer.OverlayNetwork.IPv6, d, &diags)
	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, peer.IPSecPeerID))

	return diags
}

func resourceRouterVRFIPSecPeerUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	if !d.HasChangeExcept("force_destroy") {
		return nil
	}

	routerID, vrfID, peerID, err := parseRouterVRFIPSecPeerImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	unlock := lockRouter(routerID)
	defer unlock()

	req := buildIPSecPeerRequest(d)

	_, err = c.UpdateRouterVRFIPSecPeer(routerID, vrfID, peerID, req)
	if err != nil {
		return diag.FromErr(err)
	}

	return resourceRouterVRFIPSecPeerRead(ctx, d, m)
}

func resourceRouterVRFIPSecPeerDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*ProviderClients).V3

	routerID, vrfID, peerID, err := parseRouterVRFIPSecPeerImportID(d.Id())
	if err != nil {
		return diag.FromErr(err)
	}

	force := d.Get("force_destroy").(bool)
	err = deleteRouterLink(ctx, routerLinkDelete{
		routerID: routerID,
		what:     fmt.Sprintf("IPsec peer %d on router %d VRF %d", peerID, routerID, vrfID),
		impact: func() (*gona.RouterLinkDeleteImpact, error) {
			return c.GetRouterVRFIPSecPeerDeleteImpact(routerID, vrfID, peerID)
		},
		del: func() error {
			if force {
				return c.DeleteRouterVRFIPSecPeerCascade(routerID, vrfID, peerID)
			}
			return c.DeleteRouterVRFIPSecPeer(routerID, vrfID, peerID)
		},
		force: force,
	}, lockRouter, time.Now().Add(d.Timeout(schema.TimeoutDelete)))
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId("")
	return nil
}

func resourceRouterVRFIPSecPeerImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	routerID, vrfID, peerID, err := parseRouterVRFIPSecPeerImportID(d.Id())
	if err != nil {
		return nil, fmt.Errorf("invalid import ID %q", d.Id())
	}

	d.SetId(fmt.Sprintf("%d/%d/%d", routerID, vrfID, peerID))
	d.Set("router_id", routerID)
	d.Set("vrf_id", vrfID)
	d.Set("ipsec_peer_id", peerID)

	return []*schema.ResourceData{d}, nil
}

func parseRouterVRFIPSecPeerImportID(id string) (int, int, int, error) {
	parts := strings.SplitN(id, "/", 3)
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid IPSec peer ID %q, expected \"routerId/vrfId/ipsecPeerId\"", id)
	}

	routerID, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid router_id %q: %w", parts[0], err)
	}

	vrfID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid vrf_id %q: %w", parts[1], err)
	}

	peerID, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid ipsec_peer_id %q: %w", parts[2], err)
	}

	return routerID, vrfID, peerID, nil
}
