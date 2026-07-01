package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
)

func TestAddCreatesReadyAssociationAndSwitchesRoute(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace: "default",
		Name:      "web",
		UID:       "poduid",
		NodeName:  "node1",
		Annotations: map[string]string{
			defaultEnabledAnnotation: "true",
		},
	}
	kube := newFakeKube(pod)
	oci := &fakeOCI{privateIP: &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10"}}
	r := NewTestRunner(kube, oci)
	args := testArgs()

	if err := r.Add(context.Background(), args, conf); err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	if oci.routeTable != "rt-public" {
		t.Fatalf("route table = %q, want rt-public", oci.routeTable)
	}
	name := associationName("poduid", args.ContainerID, args.IfName)
	assoc, err := kube.GetAssociation(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if assoc.Phase != PhaseReady {
		t.Fatalf("phase = %q, want %q", assoc.Phase, PhaseReady)
	}
	if assoc.PublicIPID != "pub1" {
		t.Fatalf("public IP ID = %q, want pub1", assoc.PublicIPID)
	}
}

func TestDelDeletesPublicIPAndRestoresRoute(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{Namespace: "default", Name: "web", UID: "poduid", Annotations: map[string]string{defaultEnabledAnnotation: "true"}}
	kube := newFakeKube(pod)
	oci := &fakeOCI{privateIP: &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10"}, publicIP: &PublicIP{ID: "pub1", PrivateIPID: "priv1"}}
	r := NewTestRunner(kube, oci)
	args := testArgs()
	name := associationName("poduid", args.ContainerID, args.IfName)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:                name,
		PodNamespace:        "default",
		PodName:             "web",
		PodUID:              "poduid",
		ContainerID:         args.ContainerID,
		InterfaceName:       args.IfName,
		PrivateIPID:         "priv1",
		PrivateRouteTableID: "rt-private",
		PublicIPID:          "pub1",
	}); err != nil {
		t.Fatal(err)
	}

	if err := r.Del(context.Background(), args, conf); err != nil {
		t.Fatalf("Del failed: %v", err)
	}
	if oci.routeTable != "rt-private" {
		t.Fatalf("route table = %q, want rt-private", oci.routeTable)
	}
	if len(oci.deletedPublicIPIDs) != 1 || oci.deletedPublicIPIDs[0] != "pub1" {
		t.Fatalf("deleted public IPs = %#v", oci.deletedPublicIPIDs)
	}
	if _, err := kube.GetAssociation(context.Background(), name); err != ErrNotFound {
		t.Fatalf("association still exists or unexpected error: %v", err)
	}
}

func TestCheckVerifiesPublicIPAndRouteTable(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	args := testArgs()
	name := associationName("poduid", args.ContainerID, args.IfName)
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:               name,
		PodNamespace:       "default",
		PodName:            "web",
		PodUID:             "poduid",
		ContainerID:        args.ContainerID,
		InterfaceName:      args.IfName,
		PrivateIPID:        "priv1",
		PublicRouteTableID: "rt-public",
		PublicIPID:         "pub1",
		Phase:              PhaseReady,
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{
		privateIP:  &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10", RouteTableID: "rt-public"},
		publicIP:   &PublicIP{ID: "pub1", PrivateIPID: "priv1", State: "ASSIGNED"},
		routeTable: "rt-public",
	}
	r := NewTestRunner(kube, oci)

	if err := r.Check(context.Background(), args, conf); err != nil {
		t.Fatalf("Check failed: %v", err)
	}
}

func TestCheckFailsWhenRouteTableDrifted(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	args := testArgs()
	name := associationName("poduid", args.ContainerID, args.IfName)
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:               name,
		PodNamespace:       "default",
		PodName:            "web",
		PodUID:             "poduid",
		ContainerID:        args.ContainerID,
		InterfaceName:      args.IfName,
		PrivateIPID:        "priv1",
		PublicRouteTableID: "rt-public",
		PublicIPID:         "pub1",
		Phase:              PhaseReady,
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{
		privateIP:  &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10", RouteTableID: "rt-private"},
		publicIP:   &PublicIP{ID: "pub1", PrivateIPID: "priv1", State: "ASSIGNED"},
		routeTable: "rt-private",
	}
	r := NewTestRunner(kube, oci)

	err := r.Check(context.Background(), args, conf)
	if err == nil || !strings.Contains(err.Error(), "route table") {
		t.Fatalf("Check error = %v, want route table drift", err)
	}
}

func TestCheckSkipsPodWithoutAnnotation(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{Namespace: "default", Name: "web", UID: "poduid", Annotations: map[string]string{}}
	kube := newFakeKube(pod)
	oci := &fakeOCI{}
	r := NewTestRunner(kube, oci)

	if err := r.Check(context.Background(), testArgs(), conf); err != nil {
		t.Fatalf("Check failed for pod without annotation: %v", err)
	}
}

func TestCheckFailsWhenAssociationNotReady(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	args := testArgs()
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:          associationName("poduid", args.ContainerID, args.IfName),
		PodNamespace:  "default",
		PodName:       "web",
		PodUID:        "poduid",
		ContainerID:   args.ContainerID,
		InterfaceName: args.IfName,
		Phase:         PhasePending,
	}); err != nil {
		t.Fatal(err)
	}
	r := NewTestRunner(kube, &fakeOCI{})

	err := r.Check(context.Background(), args, conf)
	if err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("Check error = %v, want not ready", err)
	}
}

func TestCheckFailsWhenPublicIPDrifted(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	args := testArgs()
	name := associationName("poduid", args.ContainerID, args.IfName)
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:               name,
		PodNamespace:       "default",
		PodName:            "web",
		PodUID:             "poduid",
		ContainerID:        args.ContainerID,
		InterfaceName:      args.IfName,
		PrivateIPID:        "priv1",
		PublicRouteTableID: "rt-public",
		PublicIPID:         "pub1",
		Phase:              PhaseReady,
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{
		privateIP:  &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10", RouteTableID: "rt-public"},
		publicIP:   &PublicIP{ID: "pub2", PrivateIPID: "priv1", State: "ASSIGNED"},
		routeTable: "rt-public",
	}
	r := NewTestRunner(kube, oci)

	err := r.Check(context.Background(), args, conf)
	if err == nil || !strings.Contains(err.Error(), "not assigned") {
		t.Fatalf("Check error = %v, want public IP drift", err)
	}
}

func TestAddAdoptsAssociationCreatedByConcurrentRetry(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		NodeName:    "node1",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	args := testArgs()
	name := associationName("poduid", args.ContainerID, args.IfName)
	existing := &Association{
		Name:                name,
		PodNamespace:        "default",
		PodName:             "web",
		PodUID:              "poduid",
		NodeName:            "node1",
		ContainerID:         args.ContainerID,
		InterfaceName:       args.IfName,
		PrivateIP:           "10.0.0.10",
		PrivateIPID:         "priv1",
		PrivateRouteTableID: "rt-private",
		PublicRouteTableID:  "rt-public",
		Phase:               PhasePending,
	}
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), existing); err != nil {
		t.Fatal(err)
	}
	kube.getAssociationMisses = 1
	oci := &fakeOCI{privateIP: &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10"}}
	r := NewTestRunner(kube, oci)

	if err := r.Add(context.Background(), args, conf); err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	assoc, err := kube.GetAssociation(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if assoc.Phase != PhaseReady || assoc.PublicIPID != "pub1" {
		t.Fatalf("association = %#v, want ready adopted association", assoc)
	}
}

func TestEnsureSameAssociationRejectsDifferentIdentity(t *testing.T) {
	err := ensureSameAssociation(
		&Association{Name: "assoc1", PodUID: "pod-a", ContainerID: "container1", InterfaceName: "eth0", PrivateIPID: "priv1"},
		&Association{Name: "assoc1", PodUID: "pod-b", ContainerID: "container1", InterfaceName: "eth0", PrivateIPID: "priv1"},
	)
	if err == nil {
		t.Fatal("ensureSameAssociation succeeded for mismatched pod UID")
	}
}

func TestAddRecordsRollbackFailuresAsPhaseFailed(t *testing.T) {
	conf := testConf(t)
	pod := &Pod{
		Namespace:   "default",
		Name:        "web",
		UID:         "poduid",
		NodeName:    "node1",
		Annotations: map[string]string{defaultEnabledAnnotation: "true"},
	}
	kube := newFakeKube(pod)
	oci := &fakeOCI{
		privateIP:                &PrivateIP{ID: "priv1", IPAddress: "10.0.0.10"},
		waitErr:                  errors.New("wait failed"),
		deleteErr:                errors.New("delete failed"),
		updateRouteErr:           errors.New("route restore failed"),
		updateRouteErrAfterCalls: 1,
	}
	r := NewTestRunner(kube, oci)
	args := testArgs()

	err := r.Add(context.Background(), args, conf)
	if err == nil || !strings.Contains(err.Error(), "wait failed") {
		t.Fatalf("Add error = %v, want wait failure", err)
	}
	assoc, err := kube.GetAssociation(context.Background(), associationName("poduid", args.ContainerID, args.IfName))
	if err != nil {
		t.Fatal(err)
	}
	if assoc.Phase != PhaseFailed {
		t.Fatalf("phase = %q, want %q", assoc.Phase, PhaseFailed)
	}
	if !strings.Contains(assoc.Reason, "delete failed") || !strings.Contains(assoc.Reason, "route restore failed") {
		t.Fatalf("reason = %q, want rollback failures", assoc.Reason)
	}
}

func testConf(t *testing.T) *NetConf {
	t.Helper()
	raw := map[string]interface{}{
		"cniVersion":          "0.3.1",
		"name":                "oci",
		"type":                "oci-public-ip",
		"compartmentId":       "compartment",
		"privateRouteTableId": "rt-private",
		"publicRouteTableId":  "rt-public",
		"prevResult": map[string]interface{}{
			"cniVersion": "0.3.1",
			"ips": []map[string]interface{}{
				{"version": "4", "address": "10.0.0.10/32"},
			},
		},
	}
	data, _ := json.Marshal(raw)
	conf, err := LoadNetConf(data)
	if err != nil {
		t.Fatal(err)
	}
	return conf
}

func testArgs() *skel.CmdArgs {
	return &skel.CmdArgs{
		ContainerID: "container1",
		IfName:      "eth0",
		Args:        "K8S_POD_NAMESPACE=default;K8S_POD_NAME=web;K8S_POD_UID=poduid",
	}
}
