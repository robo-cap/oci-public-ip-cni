package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/containernetworking/cni/pkg/skel"
	"k8s.io/klog/v2"
)

type Runner struct {
	kube Kubernetes
	oci  OCI
}

func NewRunner(stdin []byte) (*Runner, *NetConf, error) {
	conf, err := LoadNetConf(stdin)
	if err != nil {
		return nil, nil, err
	}
	kube, err := NewKubeClient(conf.KubeconfigPath)
	if err != nil {
		return nil, nil, err
	}
	oci, err := NewOCIClient(conf.OCIAuthType)
	if err != nil {
		return nil, nil, err
	}
	return &Runner{kube: kube, oci: oci}, conf, nil
}

func NewTestRunner(kube Kubernetes, oci OCI) *Runner {
	return &Runner{kube: kube, oci: oci}
}

func (r *Runner) Add(ctx context.Context, args *skel.CmdArgs, conf *NetConf) error {
	podRef, err := parsePodRef(args)
	if err != nil {
		return err
	}
	pod, err := r.kube.GetPod(ctx, podRef.Namespace, podRef.Name)
	if err != nil {
		return fmt.Errorf("get pod %s/%s: %w", podRef.Namespace, podRef.Name, err)
	}
	podRef.UID = pod.UID
	if !podWantsPublicIP(conf, pod.Annotations) {
		return nil
	}

	podIP, err := PodIPFromPrevResult(conf)
	if err != nil {
		return err
	}
	vnicID, err := r.kube.GetPodVNICID(ctx, pod.NodeName, podIP.String())
	if err != nil {
		return fmt.Errorf("find OCI VNIC for pod IP %s on node %s: %w", podIP, pod.NodeName, err)
	}
	privateIP, err := r.oci.FindPrivateIP(ctx, vnicID, podIP.String())
	if err != nil {
		return fmt.Errorf("resolve OCI private IP for pod IP %s: %w", podIP, err)
	}
	if privateIP.ID == "" {
		return fmt.Errorf("resolved OCI private IP for %s has empty OCID", podIP)
	}

	recordName := associationName(podRef.UID, args.ContainerID, args.IfName)
	record := &Association{
		Name:                recordName,
		PodNamespace:        podRef.Namespace,
		PodName:             podRef.Name,
		PodUID:              podRef.UID,
		NodeName:            pod.NodeName,
		ContainerID:         args.ContainerID,
		InterfaceName:       args.IfName,
		PrivateIP:           podIP.String(),
		PrivateIPID:         privateIP.ID,
		PrivateRouteTableID: conf.PrivateRouteTable,
		PublicRouteTableID:  conf.PublicRouteTable,
		Phase:               PhasePending,
	}
	if existing, err := r.kube.GetAssociation(ctx, recordName); err == nil {
		if err := ensureSameAssociation(existing, record); err != nil {
			return err
		}
		record = existing
	} else if errors.Is(err, ErrNotFound) {
		if err := r.kube.CreateAssociation(ctx, record); err != nil {
			if !errors.Is(err, ErrConflict) {
				return fmt.Errorf("create public IP association record: %w", err)
			}
			existing, getErr := r.kube.GetAssociation(ctx, recordName)
			if getErr != nil {
				return fmt.Errorf("load concurrently-created public IP association record: %w", getErr)
			}
			if err := ensureSameAssociation(existing, record); err != nil {
				return err
			}
			record = existing
		}
	} else {
		return fmt.Errorf("get public IP association record: %w", err)
	}
	_ = r.kube.UpdateAssociationStatus(ctx, recordName, PhasePending, record.PublicIPID, record.PublicIPAddress, "")

	cleanup := true
	createdPublicIPID := ""
	defer func() {
		if !cleanup {
			return
		}
		if err := r.rollback(context.Background(), record, createdPublicIPID); err != nil {
			_ = r.kube.UpdateAssociationStatus(context.Background(), record.Name, PhaseFailed, record.PublicIPID, record.PublicIPAddress, err.Error())
		}
	}()

	if err := r.oci.UpdatePrivateIPRouteTable(ctx, privateIP.ID, conf.PublicRouteTable); err != nil {
		_ = r.kube.UpdateAssociationStatus(ctx, recordName, PhaseFailed, "", "", fmt.Sprintf("switch private IP route table: %v", err))
		return fmt.Errorf("switch private IP %s to public route table %s: %w", privateIP.ID, conf.PublicRouteTable, err)
	}
	record.Phase = PhaseRouteUpdated
	if err := r.kube.UpdateAssociationStatus(ctx, record.Name, record.Phase, record.PublicIPID, record.PublicIPAddress, ""); err != nil {
		return fmt.Errorf("record route update: %w", err)
	}

	publicIP, err := r.oci.GetPublicIPByPrivateIP(ctx, privateIP.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("check existing public IP association: %w", err)
	}
	if publicIP == nil {
		publicIP, err = r.oci.CreateReservedPublicIP(ctx, CreatePublicIPRequest{
			CompartmentID:  conf.CompartmentID,
			PrivateIPID:    privateIP.ID,
			PublicIPPoolID: conf.PublicIPPoolID,
			DisplayName:    fmt.Sprintf("pod-%s-%s", podRef.Namespace, podRef.Name),
			Tags: map[string]string{
				"managed-by":    "oci-public-ip-cni",
				"cluster-id":    conf.ClusterID,
				"pod-namespace": podRef.Namespace,
				"pod-name":      podRef.Name,
				"pod-uid":       podRef.UID,
				"private-ip-id": privateIP.ID,
			},
		})
		if err != nil {
			_ = r.kube.UpdateAssociationStatus(ctx, recordName, PhaseFailed, "", "", fmt.Sprintf("create reserved public IP: %v", err))
			return fmt.Errorf("create reserved public IP for private IP %s: %w", privateIP.ID, err)
		}
		createdPublicIPID = publicIP.ID
	}
	record.PublicIPID = publicIP.ID
	record.PublicIPAddress = publicIP.Address
	record.Phase = PhasePublicIPCreated
	if err := r.kube.UpdateAssociationStatus(ctx, record.Name, record.Phase, record.PublicIPID, record.PublicIPAddress, ""); err != nil {
		return fmt.Errorf("record public IP creation: %w", err)
	}

	assigned, err := r.oci.WaitPublicIPAssigned(ctx, publicIP.ID, privateIP.ID, conf.waitTimeout(), conf.pollInterval())
	if err != nil {
		_ = r.kube.UpdateAssociationStatus(ctx, recordName, PhaseFailed, publicIP.ID, publicIP.Address, fmt.Sprintf("wait public IP assignment: %v", err))
		return fmt.Errorf("wait for public IP %s assignment: %w", publicIP.ID, err)
	}
	record.PublicIPAddress = assigned.Address
	record.Phase = PhaseReady
	if err := r.kube.UpdateAssociationStatus(ctx, record.Name, record.Phase, record.PublicIPID, record.PublicIPAddress, ""); err != nil {
		return fmt.Errorf("record ready public IP association: %w", err)
	}
	cleanup = false
	return nil
}

func (r *Runner) Check(ctx context.Context, args *skel.CmdArgs, conf *NetConf) error {
	podRef, err := parsePodRef(args)
	if err != nil {
		return err
	}
	pod, err := r.kube.GetPod(ctx, podRef.Namespace, podRef.Name)
	if err != nil {
		return err
	}
	if !podWantsPublicIP(conf, pod.Annotations) {
		return nil
	}
	recordName := associationName(string(pod.UID), args.ContainerID, args.IfName)
	record, err := r.kube.GetAssociation(ctx, recordName)
	if err != nil {
		return err
	}
	if record.Phase != PhaseReady {
		return fmt.Errorf("public IP association %s is %s, not ready", record.Name, record.Phase)
	}
	publicIP, err := r.oci.GetPublicIPByPrivateIP(ctx, record.PrivateIPID)
	if err != nil {
		return fmt.Errorf("verify OCI public IP assignment for private IP %s: %w", record.PrivateIPID, err)
	}
	if publicIP.ID != record.PublicIPID || publicIP.PrivateIPID != record.PrivateIPID || publicIP.State != "ASSIGNED" {
		return fmt.Errorf("public IP association %s is not assigned in OCI: publicIPID=%q privateIPID=%q state=%q", record.Name, publicIP.ID, publicIP.PrivateIPID, publicIP.State)
	}
	privateIP, err := r.oci.GetPrivateIP(ctx, record.PrivateIPID)
	if err != nil {
		return fmt.Errorf("verify OCI private IP route table for private IP %s: %w", record.PrivateIPID, err)
	}
	if privateIP.RouteTableID != record.PublicRouteTableID {
		return fmt.Errorf("public IP association %s has private IP route table %q, want public route table %q", record.Name, privateIP.RouteTableID, record.PublicRouteTableID)
	}
	return nil
}

func (r *Runner) Del(ctx context.Context, args *skel.CmdArgs, conf *NetConf) error {
	podRef, err := parsePodRef(args)
	if err != nil {
		return err
	}
	var record *Association
	if pod, err := r.kube.GetPod(ctx, podRef.Namespace, podRef.Name); err == nil {
		record, err = r.kube.GetAssociation(ctx, associationName(pod.UID, args.ContainerID, args.IfName))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	} else if !errors.Is(err, ErrNotFound) {
		klog.ErrorS(err, "failed to get pod during DEL; falling back to container association lookup", "namespace", podRef.Namespace, "pod", podRef.Name, "containerID", args.ContainerID, "ifName", args.IfName)
	}
	if record == nil {
		records, err := r.kube.ListAssociationsForContainer(ctx, podRef.Namespace, podRef.Name, args.ContainerID, args.IfName)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		record = records[0]
	}
	routeTableID := record.PrivateRouteTableID
	if routeTableID == "" {
		routeTableID = conf.PrivateRouteTable
	}
	if record.PrivateIPID != "" {
		if err := r.oci.UpdatePrivateIPRouteTable(ctx, record.PrivateIPID, routeTableID); err != nil && !errors.Is(err, ErrNotFound) {
			_ = r.kube.UpdateAssociationStatus(ctx, record.Name, PhaseCleanupFailed, record.PublicIPID, record.PublicIPAddress, fmt.Sprintf("restore private route table: %v", err))
			return fmt.Errorf("restore private IP %s route table %s: %w", record.PrivateIPID, routeTableID, err)
		}
	}
	if record.PublicIPID != "" {
		if err := r.oci.DeletePublicIP(ctx, record.PublicIPID); err != nil && !errors.Is(err, ErrNotFound) {
			_ = r.kube.UpdateAssociationStatus(ctx, record.Name, PhaseCleanupFailed, record.PublicIPID, record.PublicIPAddress, fmt.Sprintf("delete public IP: %v", err))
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

func (r *Runner) rollback(ctx context.Context, record *Association, createdPublicIPID string) error {
	var failures []string
	if createdPublicIPID != "" {
		if err := r.oci.DeletePublicIP(ctx, createdPublicIPID); err != nil && !errors.Is(err, ErrNotFound) {
			failures = append(failures, fmt.Sprintf("delete public IP %s: %v", createdPublicIPID, err))
		}
	}
	if record.PrivateIPID != "" && record.PrivateRouteTableID != "" {
		if err := r.oci.UpdatePrivateIPRouteTable(ctx, record.PrivateIPID, record.PrivateRouteTableID); err != nil && !errors.Is(err, ErrNotFound) {
			failures = append(failures, fmt.Sprintf("restore private IP %s route table %s: %v", record.PrivateIPID, record.PrivateRouteTableID, err))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("rollback failed: %s", strings.Join(failures, "; "))
	}
	return nil
}

func parsePodRef(args *skel.CmdArgs) (PodRef, error) {
	ref := PodRef{}
	for _, part := range strings.Split(args.Args, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch k {
		case "K8S_POD_NAMESPACE":
			ref.Namespace = v
		case "K8S_POD_NAME":
			ref.Name = v
		case "K8S_POD_UID":
			ref.UID = v
		}
	}
	if ref.Namespace == "" || ref.Name == "" {
		return PodRef{}, fmt.Errorf("K8S_POD_NAMESPACE and K8S_POD_NAME CNI args are required")
	}
	return ref, nil
}

func podWantsPublicIP(conf *NetConf, annotations map[string]string) bool {
	if conf.RuntimeConfig != nil && conf.RuntimeConfig.PublicIP != nil && conf.RuntimeConfig.PublicIP.Enabled != nil {
		return *conf.RuntimeConfig.PublicIP.Enabled
	}
	return strings.EqualFold(annotations[conf.EnabledAnnotation], "true")
}

func associationName(podUID, containerID, ifName string) string {
	return DNS1123Hash(podUID + "-" + containerID + "-" + ifName)
}

func ensureSameAssociation(existing, desired *Association) error {
	if existing.PodUID != desired.PodUID ||
		existing.ContainerID != desired.ContainerID ||
		existing.InterfaceName != desired.InterfaceName ||
		existing.PrivateIPID != desired.PrivateIPID {
		return fmt.Errorf("association %s already exists for a different pod/network identity", existing.Name)
	}
	return nil
}
