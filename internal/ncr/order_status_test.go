package ncr

import "testing"

func TestParentOrderStatusPrecedence(t *testing.T) {
	for _, tc := range []struct {
		o    obj25
		want bool
	}{
		{obj25{"workOrderStatus": "RL", "status": "1"}, true},
		{obj25{"workOrderStatus": "CO", "status": "RELEASED"}, false},
		{obj25{"woStatus": "STARTED"}, true},
		{obj25{"status": "RELEASED"}, true},
		{obj25{}, false},
	} {
		if activeParentOrder(tc.o) != tc.want {
			t.Errorf("unexpected eligibility for %v", tc.o)
		}
	}
}

func TestParentRouteID(t *testing.T) {
	summary := obj25{"routeId": "100"}
	if parentRouteID(obj25{"routeId": 0, "routingId": 123}, summary) != "123" {
		t.Fatal("lost detail route")
	}
	if parentRouteID(nil, summary) != "100" {
		t.Fatal("lost summary route")
	}
	if parentRouteID(obj25{"routeId": 0}, nil) != "" {
		t.Fatal("invalid route")
	}
}
