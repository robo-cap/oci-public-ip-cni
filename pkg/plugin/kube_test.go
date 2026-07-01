package plugin

import (
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestVNICIDFromNPNFindsAddress(t *testing.T) {
	item := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "node-npn"},
		"status": map[string]interface{}{
			"vnics": []interface{}{
				map[string]interface{}{"vnicId": "vnic1", "addresses": []interface{}{"10.0.0.10"}},
			},
		},
	}}
	got, err := vnicIDFromNPN(item, "10.0.0.10")
	if err != nil {
		t.Fatalf("vnicIDFromNPN failed: %v", err)
	}
	if got != "vnic1" {
		t.Fatalf("vnicIDFromNPN = %q, want vnic1", got)
	}
}

func TestVNICIDFromNPNFindsPodAddress(t *testing.T) {
	item := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "node-npn"},
		"status": map[string]interface{}{
			"vnics": []interface{}{
				map[string]interface{}{
					"vnicId": "vnic1",
					"podAddresses": []interface{}{
						map[string]interface{}{"v4": "10.0.0.10"},
					},
				},
			},
		},
	}}
	got, err := vnicIDFromNPN(item, "10.0.0.10")
	if err != nil {
		t.Fatalf("vnicIDFromNPN failed: %v", err)
	}
	if got != "vnic1" {
		t.Fatalf("vnicIDFromNPN = %q, want vnic1", got)
	}
}

func TestVNICIDFromNPNReturnsNotFound(t *testing.T) {
	item := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "node-npn"},
		"status": map[string]interface{}{
			"vnics": []interface{}{
				map[string]interface{}{"vnicId": "vnic1", "addresses": []interface{}{"10.0.0.11"}},
			},
		},
	}}
	_, err := vnicIDFromNPN(item, "10.0.0.10")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("vnicIDFromNPN error = %v, want ErrNotFound", err)
	}
}

func TestVNICIDFromNPNRejectsEmptyVNICID(t *testing.T) {
	item := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{"name": "node-npn"},
		"status": map[string]interface{}{
			"vnics": []interface{}{
				map[string]interface{}{"addresses": []interface{}{"10.0.0.10"}},
			},
		},
	}}
	_, err := vnicIDFromNPN(item, "10.0.0.10")
	if err == nil {
		t.Fatal("vnicIDFromNPN succeeded with empty vnicId")
	}
}

func TestAssociationObjectRoundTripUsesV1Beta1(t *testing.T) {
	assoc := &Association{
		Name:                "assoc1",
		PodNamespace:        "default",
		PodName:             "web",
		PodUID:              "uid1",
		NodeName:            "node1",
		ContainerID:         "container1",
		InterfaceName:       "eth0",
		PrivateIP:           "10.0.0.10",
		PrivateIPID:         "priv1",
		PrivateRouteTableID: "rt-private",
		PublicRouteTableID:  "rt-public",
		PublicIPID:          "pub1",
		PublicIPAddress:     "203.0.113.10",
		Phase:               PhaseReady,
		CleanupAttempts:     2,
	}
	obj := associationToObject(assoc)
	if obj.GetAPIVersion() != "oci.oraclecloud.com/v1beta1" {
		t.Fatalf("apiVersion = %q, want oci.oraclecloud.com/v1beta1", obj.GetAPIVersion())
	}
	got := associationFromObject(obj)
	if got.Name != assoc.Name || got.CleanupAttempts != assoc.CleanupAttempts || got.PublicIPID != assoc.PublicIPID {
		t.Fatalf("associationFromObject = %#v", got)
	}
}
