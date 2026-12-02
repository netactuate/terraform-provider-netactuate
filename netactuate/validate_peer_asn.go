package netactuate

import (
	"fmt"
	"math"
)

// maxPeerASN is the largest 4-byte ASN. It is typed int64 so the package compiles on 32-bit
// targets, where an untyped 4294967295 passed as an int overflows.
const maxPeerASN int64 = 4294967295

// validatePeerASN accepts a BGP peer ASN from 1 to 4294967295. It compares as int64 instead of
// using validation.IntBetween(int, int), so it builds for 386 and arm.
//
// On a 32-bit build schema.TypeInt is a 32-bit int. SDK v2.38 decodes a config number into int
// before calling this function, and rejects a number above 2147483647 itself ("Attribute must be a
// whole number"), so on 32-bit the 64-bit build message below is reached only by callers that pass
// the value in directly. The float64 case is kept for those callers.
func validatePeerASN(i interface{}, k string) ([]string, []error) {
	var v int64
	switch t := i.(type) {
	case int:
		v = int64(t)
	case int64:
		v = t
	case float64:
		if t != math.Trunc(t) || t < math.MinInt64 || t >= math.MaxInt64 {
			return nil, []error{fmt.Errorf("expected %s to be a whole number, got %v", k, t)}
		}
		v = int64(t)
	default:
		return nil, []error{fmt.Errorf("expected type of %s to be integer", k)}
	}
	if err := checkPeerASN(v, int64(math.MaxInt), k); err != nil {
		return nil, []error{err}
	}
	return peerASNWarnings(int64(math.MaxInt)), nil
}

// peerASNWarnings warns on a 32-bit build that the gateway side of the session may not be readable:
// NetActuate gateway ASNs are 4-byte private ASNs above 2147483647, which a 32-bit int cannot hold.
func peerASNWarnings(hostMaxInt int64) []string {
	if hostMaxInt >= maxPeerASN {
		return nil
	}
	return []string{fmt.Sprintf("this is a 32-bit build: the bgp block reads gateway_asn, a 4-byte ASN above %d that a 32-bit build cannot hold, so reads may fail; use a 64-bit Terraform build for VPC attachment BGP", hostMaxInt)}
}

// checkPeerASN holds the range rule. hostMaxInt is math.MaxInt of the running build, passed in so
// tests can exercise the 32-bit and 64-bit behaviour on either host.
func checkPeerASN(v, hostMaxInt int64, k string) error {
	if v < 1 || v > maxPeerASN {
		return fmt.Errorf("expected %s to be in the range (1 - %d), got %d", k, maxPeerASN, v)
	}
	if v > hostMaxInt {
		return fmt.Errorf("%s %d is above %d, the largest integer this 32-bit build can hold: 4-byte ASNs above %d need a 64-bit Terraform build", k, v, hostMaxInt, hostMaxInt)
	}
	return nil
}
