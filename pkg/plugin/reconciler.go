package plugin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/klog/v2"
)

const reconcileMinRecordAge = 2 * time.Minute
const cleanupFailedInitialBackoff = time.Minute
const cleanupFailedMaxBackoff = 30 * time.Minute

type Reconciler struct {
	kube Kubernetes
	oci  OCI
}

func NewReconciler(kube Kubernetes, oci OCI) *Reconciler {
	return &Reconciler{kube: kube, oci: oci}
}

func NewDefaultReconciler(kubeconfigPath, ociAuthType string) (*Reconciler, error) {
	kube, err := NewKubeClient(kubeconfigPath)
	if err != nil {
		return nil, err
	}
	oci, err := NewOCIClient(ociAuthType)
	if err != nil {
		return nil, err
	}
	return NewReconciler(kube, oci), nil
}

func (r *Reconciler) Run(ctx context.Context, nodeName string, interval time.Duration) error {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := r.ReconcileOnce(ctx, nodeName); err != nil {
			klog.ErrorS(err, "reconcile failed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Reconciler) ReconcileOnce(ctx context.Context, nodeName string) error {
	var records []*Association
	var err error
	if nodeName == "" {
		records, err = r.kube.ListAssociations(ctx)
	} else {
		records, err = r.kube.ListAssociationsForNode(ctx, nodeName)
	}
	if err != nil {
		return err
	}
	for _, record := range records {
		if recordAge(record) < reconcileMinRecordAge && record.Phase != PhaseCleanupFailed {
			continue
		}
		if record.Phase == PhaseCleanupFailed && recordAge(record) < cleanupFailedBackoff(record) {
			klog.V(4).InfoS("skipping cleanup-failed association until backoff expires", "association", record.Name, "age", recordAge(record), "backoff", cleanupFailedBackoff(record), "attempts", record.CleanupAttempts)
			continue
		}
		if shouldCleanup, err := r.shouldCleanup(ctx, record); err != nil {
			klog.ErrorS(err, "skip association", "association", record.Name)
			continue
		} else if shouldCleanup {
			if err := r.cleanup(ctx, record); err != nil {
				_ = r.kube.UpdateAssociationStatus(ctx, record.Name, PhaseCleanupFailed, record.PublicIPID, record.PublicIPAddress, err.Error())
				klog.ErrorS(err, "cleanup association failed", "association", record.Name)
			}
		}
	}
	return nil
}

func cleanupFailedBackoff(record *Association) time.Duration {
	attempts := record.CleanupAttempts
	if attempts <= 1 {
		return cleanupFailedInitialBackoff
	}
	backoff := cleanupFailedInitialBackoff
	for i := int64(1); i < attempts && backoff < cleanupFailedMaxBackoff; i++ {
		backoff *= 2
	}
	if backoff > cleanupFailedMaxBackoff {
		return cleanupFailedMaxBackoff
	}
	return backoff
}

func (r *Reconciler) shouldCleanup(ctx context.Context, record *Association) (bool, error) {
	if record.Phase == PhaseCleanupFailed || record.Phase == PhaseReleased {
		return true, nil
	}
	pod, err := r.kube.GetPod(ctx, record.PodNamespace, record.PodName)
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if pod.UID != "" && record.PodUID != "" && pod.UID != record.PodUID {
		return true, nil
	}
	// Keep live records, including PhaseFailed records. A failed ADD for a live
	// sandbox must remain visible for operators; reconciliation cannot re-run CNI
	// ADD and must not silently delete the requested public IP association state.
	return false, nil
}

func (r *Reconciler) cleanup(ctx context.Context, record *Association) error {
	routeTableID := record.PrivateRouteTableID
	if record.PrivateIPID != "" && routeTableID != "" {
		if err := r.oci.UpdatePrivateIPRouteTable(ctx, record.PrivateIPID, routeTableID); err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("restore private IP %s route table %s: %w", record.PrivateIPID, routeTableID, err)
		}
	}
	if record.PublicIPID != "" {
		if err := r.oci.DeletePublicIP(ctx, record.PublicIPID); err != nil && !errors.Is(err, ErrNotFound) {
			return fmt.Errorf("delete public IP %s: %w", record.PublicIPID, err)
		}
	}
	if err := r.kube.UpdateAssociationStatus(ctx, record.Name, PhaseReleased, record.PublicIPID, record.PublicIPAddress, ""); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := r.kube.DeleteAssociation(ctx, record.Name); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

func recordAge(record *Association) time.Duration {
	t := record.UpdatedAt
	if t.IsZero() {
		t = record.CreatedAt
	}
	if t.IsZero() {
		return reconcileMinRecordAge
	}
	return time.Since(t)
}
