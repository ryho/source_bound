package store

import "testing"

func TestCheckoutExpirationCutoff(t *testing.T) {
	for _, expires := range []int64{0, 3599, 3600, 3601} {
		order := StoredRecord{SessionExpires: expires}
		if got := order.checkoutExpiredBy(3600); got != (expires == 3599 || expires == 3600) {
			t.Errorf("expiration %d, cutoff 3600: got %v", expires, got)
		}
	}
}
