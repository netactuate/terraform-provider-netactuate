package netactuate

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// setCredentialValue writes a credential into state ONLY when the API actually returned one.
//
// WHY. A read does not always return them. GET /storage/buckets/{id} can answer with
// "credentials": {} for a bucket created moments earlier, and a token that may read storage but
// not manage it gets an answer without the keys and the storage cluster ID. Writing those empty
// values into state makes a REFRESH destroy the access key, secret key, user key and cluster ID
// the customer was issued, and anything referencing them silently becomes empty.
//
// An absent value therefore means "not shown", not "gone". A resource that is gone answers 404
// and leaves state.
func setCredentialValue(key string, apiValue interface{}, d *schema.ResourceData, diags *diag.Diagnostics) {
	switch v := apiValue.(type) {
	case string:
		if v == "" {
			return
		}
	case []string:
		if len(v) == 0 {
			return
		}
	}
	setValue(key, apiValue, d, diags)
}

// warnMissingCredentials adds one warning that names the keys still empty in state. Callers use
// it on the first read only, so a configuration that never needs the values is told once.
func warnMissingCredentials(d *schema.ResourceData, diags *diag.Diagnostics, permission string, keys ...string) {
	var missing []string
	for _, key := range keys {
		if d.Get(key).(string) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return
	}
	*diags = append(*diags, diag.Diagnostic{
		Severity: diag.Warning,
		Summary:  "Storage credentials were not returned",
		Detail: fmt.Sprintf("The API answered for storage ID %s without %s. These attributes are empty in state. "+
			"The API returns them only to a token with the %s permission, and they can take a short time to appear after a create. "+
			"To fill them in, run \"terraform apply -refresh-only\" with a token that has this permission.",
			d.Id(), strings.Join(missing, ", "), permission),
	})
}
