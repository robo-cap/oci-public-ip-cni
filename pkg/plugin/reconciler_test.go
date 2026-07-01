package plugin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReconcilerCleansAssociationWhenPodGone(t *testing.T) {
	kube := newFakeKube(nil)
	assoc := &Association{
		Name:                "assoc1",
		NodeName:            "node1",
		PodNamespace:        "default",
		PodName:             "gone",
		PodUID:              "uid1",
		PrivateIPID:         "priv1",
		PrivateRouteTableID: "rt-private",
		PublicIPID:          "pub1",
	}
	if err := kube.CreateAssociation(context.Background(), assoc); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{publicIP: &PublicIP{ID: "pub1", PrivateIPID: "priv1"}}
	r := NewReconciler(kube, oci)

	if err := r.ReconcileOnce(context.Background(), "node1"); err != nil {
		t.Fatalf("ReconcileOnce failed: %v", err)
	}
	if len(oci.deletedPublicIPIDs) != 1 || oci.deletedPublicIPIDs[0] != "pub1" {
		t.Fatalf("deleted public IPs = %#v", oci.deletedPublicIPIDs)
	}
	if oci.routeTable != "rt-private" {
		t.Fatalf("route table = %q, want rt-private", oci.routeTable)
	}
	if _, err := kube.GetAssociation(context.Background(), "assoc1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("association cleanup error = %v, want ErrNotFound", err)
	}
}

func TestReconcilerLeavesLivePodAssociation(t *testing.T) {
	pod := &Pod{Namespace: "default", Name: "live", UID: "uid1", NodeName: "node1"}
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:         "assoc1",
		NodeName:     "node1",
		PodNamespace: "default",
		PodName:      "live",
		PodUID:       "uid1",
		Phase:        PhaseReady,
		PublicIPID:   "pub1",
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{}
	r := NewReconciler(kube, oci)

	if err := r.ReconcileOnce(context.Background(), "node1"); err != nil {
		t.Fatalf("ReconcileOnce failed: %v", err)
	}
	if len(oci.deletedPublicIPIDs) != 0 {
		t.Fatalf("deleted public IPs = %#v, want none", oci.deletedPublicIPIDs)
	}
	if _, err := kube.GetAssociation(context.Background(), "assoc1"); err != nil {
		t.Fatalf("association missing: %v", err)
	}
}

func TestReconcilerLeavesLiveFailedAssociation(t *testing.T) {
	pod := &Pod{Namespace: "default", Name: "live", UID: "uid1", NodeName: "node1"}
	kube := newFakeKube(pod)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:         "assoc1",
		NodeName:     "node1",
		PodNamespace: "default",
		PodName:      "live",
		PodUID:       "uid1",
		Phase:        PhaseFailed,
		PublicIPID:   "pub1",
		UpdatedAt:    time.Now().Add(-10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{}
	r := NewReconciler(kube, oci)

	if err := r.ReconcileOnce(context.Background(), "node1"); err != nil {
		t.Fatalf("ReconcileOnce failed: %v", err)
	}
	if len(oci.deletedPublicIPIDs) != 0 {
		t.Fatalf("deleted public IPs = %#v, want none", oci.deletedPublicIPIDs)
	}
	if _, err := kube.GetAssociation(context.Background(), "assoc1"); err != nil {
		t.Fatalf("association missing: %v", err)
	}
}

func TestCleanupFailedBackoff(t *testing.T) {
	tests := []struct {
		attempts int64
		want     time.Duration
	}{
		{attempts: 0, want: time.Minute},
		{attempts: 1, want: time.Minute},
		{attempts: 2, want: 2 * time.Minute},
		{attempts: 3, want: 4 * time.Minute},
		{attempts: 10, want: 30 * time.Minute},
	}
	for _, tt := range tests {
		got := cleanupFailedBackoff(&Association{CleanupAttempts: tt.attempts})
		if got != tt.want {
			t.Fatalf("cleanupFailedBackoff(%d) = %v, want %v", tt.attempts, got, tt.want)
		}
	}
}

func TestShouldCleanupPodGoneAndUIDChanged(t *testing.T) {
	r := NewReconciler(newFakeKube(nil), &fakeOCI{})
	should, err := r.shouldCleanup(context.Background(), &Association{PodNamespace: "default", PodName: "gone"})
	if err != nil {
		t.Fatalf("shouldCleanup returned error: %v", err)
	}
	if !should {
		t.Fatal("shouldCleanup = false for missing pod, want true")
	}

	pod := &Pod{Namespace: "default", Name: "web", UID: "new-uid"}
	r = NewReconciler(newFakeKube(pod), &fakeOCI{})
	should, err = r.shouldCleanup(context.Background(), &Association{PodNamespace: "default", PodName: "web", PodUID: "old-uid"})
	if err != nil {
		t.Fatalf("shouldCleanup returned error: %v", err)
	}
	if !should {
		t.Fatal("shouldCleanup = false for UID mismatch, want true")
	}
}

func TestReconcilerSkipsCleanupFailedAssociationDuringBackoff(t *testing.T) {
	kube := newFakeKube(nil)
	if err := kube.CreateAssociation(context.Background(), &Association{
		Name:                "assoc1",
		NodeName:            "node1",
		PodNamespace:        "default",
		PodName:             "gone",
		Phase:               PhaseCleanupFailed,
		PrivateIPID:         "priv1",
		PrivateRouteTableID: "rt-private",
		PublicIPID:          "pub1",
		CleanupAttempts:     2,
		UpdatedAt:           time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	oci := &fakeOCI{publicIP: &PublicIP{ID: "pub1", PrivateIPID: "priv1"}}
	r := NewReconciler(kube, oci)

	if err := r.ReconcileOnce(context.Background(), "node1"); err != nil {
		t.Fatalf("ReconcileOnce failed: %v", err)
	}
	if len(oci.deletedPublicIPIDs) != 0 {
		t.Fatalf("deleted public IPs = %#v, want none during backoff", oci.deletedPublicIPIDs)
	}
	if _, err := kube.GetAssociation(context.Background(), "assoc1"); err != nil {
		t.Fatalf("association missing: %v", err)
	}
}
