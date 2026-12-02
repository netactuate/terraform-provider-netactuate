package netactuate

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestCheckPeerASNBothIntSizes(t *testing.T) {
	const max32, max64 = int64(math.MaxInt32), int64(math.MaxInt64)
	cases := []struct {
		v       int64
		host    int64
		wantErr string
	}{
		{1, max64, ""},
		{4294967295, max64, ""},
		{2147483648, max64, ""},
		{0, max64, "in the range (1 - 4294967295)"},
		{-1, max64, "in the range (1 - 4294967295)"},
		{4294967296, max64, "in the range (1 - 4294967295)"},
		{1, max32, ""},
		{65001, max32, ""},
		{2147483647, max32, ""},
		{2147483648, max32, "need a 64-bit Terraform build"},
		{4294967295, max32, "need a 64-bit Terraform build"},
		{0, max32, "in the range (1 - 4294967295)"},
		{4294967296, max32, "in the range (1 - 4294967295)"},
	}
	for _, c := range cases {
		err := checkPeerASN(c.v, c.host, "peer_asn")
		if c.wantErr == "" {
			if err != nil {
				t.Errorf("checkPeerASN(%d, host %d) = %v, want nil", c.v, c.host, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("checkPeerASN(%d, host %d) = %v, want error containing %q", c.v, c.host, err, c.wantErr)
		}
	}
}

// TestValidatePeerASNThisHost runs the schema validator with the values the SDK passes on the
// build running the test: int when the number fits in int, float64 when it does not.
func TestValidatePeerASNThisHost(t *testing.T) {
	sdkValue := func(v int64) interface{} {
		if v >= math.MinInt && v <= math.MaxInt {
			return int(v)
		}
		return float64(v)
	}
	ok := []int64{1, 65001, 2147483647}
	bad := []int64{0, -1, 4294967296}
	if strconv.IntSize == 64 {
		ok = append(ok, 2147483648, 4294967295)
	} else {
		bad = append(bad, 2147483648, 4294967295)
	}
	for _, v := range ok {
		if _, errs := validatePeerASN(sdkValue(v), "peer_asn"); len(errs) != 0 {
			t.Errorf("validatePeerASN(%d) on %d-bit = %v, want no error", v, strconv.IntSize, errs)
		}
	}
	for _, v := range bad {
		if _, errs := validatePeerASN(sdkValue(v), "peer_asn"); len(errs) != 1 {
			t.Errorf("validatePeerASN(%d) on %d-bit = %v, want one error", v, strconv.IntSize, errs)
		}
	}
	if strconv.IntSize == 32 {
		_, errs := validatePeerASN(float64(4294967295), "peer_asn")
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "need a 64-bit Terraform build") {
			t.Errorf("32-bit error for 4294967295 = %v, want the 64-bit build message", errs)
		}
	}
	for _, v := range []interface{}{"65001", 1.5} {
		if _, errs := validatePeerASN(v, "peer_asn"); len(errs) != 1 {
			t.Errorf("validatePeerASN(%#v) = %v, want one error", v, errs)
		}
	}
}

func TestPeerASNWarnings(t *testing.T) {
	if w := peerASNWarnings(math.MaxInt64); len(w) != 0 {
		t.Errorf("64-bit warnings = %v, want none", w)
	}
	if w := peerASNWarnings(math.MaxInt32); len(w) != 1 || !strings.Contains(w[0], "64-bit Terraform build") {
		t.Errorf("32-bit warnings = %v, want one naming the 64-bit build", w)
	}
}

func TestDrop3BGPSchemaPeerASNValidator(t *testing.T) {
	f := drop3BGPSchema(false).Elem.(*schema.Resource).Schema["peer_asn"]
	if f.ValidateFunc == nil {
		t.Fatal("peer_asn has no ValidateFunc")
	}
	if _, errs := f.ValidateFunc(0, "peer_asn"); len(errs) != 1 {
		t.Errorf("peer_asn 0 = %v, want one error", errs)
	}
	if _, errs := f.ValidateFunc(65001, "peer_asn"); len(errs) != 0 {
		t.Errorf("peer_asn 65001 = %v, want no error", errs)
	}
	if c := drop3BGPSchema(true).Elem.(*schema.Resource).Schema["peer_asn"]; c.ValidateFunc != nil {
		t.Error("computed peer_asn keeps a ValidateFunc")
	}
}

// TestPeerASNThroughSDKConfig validates peer_asn through the SDK's own config path. On a 32-bit build
// the SDK rejects a number above 2147483647 before the validator runs, with its own whole-number error.
func TestPeerASNThroughSDKConfig(t *testing.T) {
	r := &schema.Resource{Schema: map[string]*schema.Schema{"bgp": drop3BGPSchema(false)}}
	block := r.CoreConfigSchema()
	validate := func(asn int64) (diag.Diagnostics, string) {
		bgp := cty.ObjectVal(map[string]cty.Value{"peer_asn": cty.NumberIntVal(asn), "max_prefix": cty.NumberIntVal(100), "password": cty.NullVal(cty.String)})
		cfg := terraform.NewResourceConfigShimmed(cty.ObjectVal(map[string]cty.Value{"bgp": cty.ListVal([]cty.Value{bgp})}), block)
		d := r.Validate(cfg)
		msg := ""
		for _, x := range d {
			msg += x.Summary + " " + x.Detail + "; "
		}
		return d, msg
	}
	ok := []int64{1, 65001, 2147483647}
	bad := []int64{0, 4294967296}
	if strconv.IntSize == 64 {
		ok = append(ok, 4294967295)
	} else {
		bad = append(bad, 4294967295)
	}
	for _, v := range ok {
		if d, msg := validate(v); d.HasError() {
			t.Errorf("peer_asn %d on %d-bit: %s", v, strconv.IntSize, msg)
		}
	}
	for _, v := range bad {
		if d, msg := validate(v); !d.HasError() {
			t.Errorf("peer_asn %d on %d-bit: no error (%s)", v, strconv.IntSize, msg)
		}
	}
	if strconv.IntSize == 32 {
		if _, msg := validate(4294967295); !strings.Contains(msg, "must be a whole number") {
			t.Errorf("32-bit message for 4294967295 = %q", msg)
		}
	}
}
