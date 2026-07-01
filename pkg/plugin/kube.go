package plugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	crdGroup   = "oci.oraclecloud.com"
	crdVersion = "v1beta1"
)

var associationGVR = schema.GroupVersionResource{
	Group:    crdGroup,
	Version:  crdVersion,
	Resource: "podpublicipassociations",
}

var nativePodNetworkGVR = schema.GroupVersionResource{
	Group:    "oci.oraclecloud.com",
	Version:  "v1beta1",
	Resource: "nativepodnetworks",
}

type KubeClient struct {
	core kubernetes.Interface
	dyn  dynamic.Interface
}

func NewKubeClient(kubeconfigPath string) (*KubeClient, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		if envPath := os.Getenv("KUBECONFIG"); envPath != "" {
			kubeconfigPath = envPath
		}
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfigPath)
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig from %s: %w", kubeconfigPath, err)
		}
	}
	core, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create core kube client: %w", err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create dynamic kube client: %w", err)
	}
	return &KubeClient{core: core, dyn: dyn}, nil
}

func (k *KubeClient) GetPod(ctx context.Context, namespace, name string) (*Pod, error) {
	p, err := k.core.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return podFromKube(p), nil
}

func (k *KubeClient) GetPodVNICID(ctx context.Context, nodeName, podIP string) (string, error) {
	if npnName, err := k.nativePodNetworkNameForNode(ctx, nodeName); err == nil && npnName != "" {
		item, err := k.dyn.Resource(nativePodNetworkGVR).Get(ctx, npnName, metav1.GetOptions{})
		if err == nil {
			return vnicIDFromNPN(item, podIP)
		}
		if !apierrors.IsNotFound(err) {
			return "", err
		}
	}
	list, err := k.dyn.Resource(nativePodNetworkGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	for i := range list.Items {
		item := &list.Items[i]
		if !ownedByNode(item, nodeName) {
			continue
		}
		vnicID, err := vnicIDFromNPN(item, podIP)
		if err == nil {
			return vnicID, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
	}
	return "", ErrNotFound
}

func (k *KubeClient) nativePodNetworkNameForNode(ctx context.Context, nodeName string) (string, error) {
	node, err := k.core.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	providerID := node.Spec.ProviderID
	if providerID == "" {
		return "", nil
	}
	idx := strings.LastIndex(providerID, ".")
	if !strings.Contains(providerID, "ocid1.instance.") || idx < 0 || idx == len(providerID)-1 {
		return "", nil
	}
	return providerID[idx+1:], nil
}

func (k *KubeClient) GetAssociation(ctx context.Context, name string) (*Association, error) {
	obj, err := k.dyn.Resource(associationGVR).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return associationFromObject(obj), nil
}

func (k *KubeClient) ListAssociations(ctx context.Context) ([]*Association, error) {
	list, err := k.dyn.Resource(associationGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]*Association, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, associationFromObject(&list.Items[i]))
	}
	return out, nil
}

func (k *KubeClient) ListAssociationsForNode(ctx context.Context, nodeName string) ([]*Association, error) {
	list, err := k.dyn.Resource(associationGVR).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("oci.oraclecloud.com/node-name=%s", nodeName),
	})
	if err != nil {
		return nil, err
	}
	out := make([]*Association, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, associationFromObject(&list.Items[i]))
	}
	if len(out) > 0 {
		return out, nil
	}
	// Fallback for malformed or older records that predate the node-name label.
	all, err := k.ListAssociations(ctx)
	if err != nil {
		return nil, err
	}
	for _, assoc := range all {
		if assoc.NodeName == nodeName {
			out = append(out, assoc)
		}
	}
	return out, nil
}

func (k *KubeClient) CreateAssociation(ctx context.Context, assoc *Association) error {
	_, err := k.dyn.Resource(associationGVR).Create(ctx, associationToObject(assoc), metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return ErrConflict
	}
	return err
}

func (k *KubeClient) UpdateAssociationStatus(ctx context.Context, name, phase, publicIPID, publicIPAddress, reason string) error {
	current, err := k.dyn.Resource(associationGVR).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return ErrNotFound
		}
		return err
	}
	assoc := associationFromObject(current)
	assoc.Phase = phase
	assoc.PublicIPID = publicIPID
	assoc.PublicIPAddress = publicIPAddress
	assoc.Reason = reason
	if phase == PhaseCleanupFailed {
		assoc.CleanupAttempts++
	} else if phase == PhaseReleased || phase == PhaseReady {
		assoc.CleanupAttempts = 0
	}
	now := time.Now().UTC()
	if assoc.CreatedAt.IsZero() {
		if creation := current.GetCreationTimestamp(); !creation.IsZero() {
			assoc.CreatedAt = creation.Time.UTC()
		} else {
			assoc.CreatedAt = now
		}
	}
	assoc.UpdatedAt = now
	next := associationToObject(assoc)
	next.SetResourceVersion(current.GetResourceVersion())
	_, err = k.dyn.Resource(associationGVR).UpdateStatus(ctx, next, metav1.UpdateOptions{})
	return err
}

func (k *KubeClient) DeleteAssociation(ctx context.Context, name string) error {
	err := k.dyn.Resource(associationGVR).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

func (k *KubeClient) ListAssociationsForContainer(ctx context.Context, namespace, podName, containerID, ifName string) ([]*Association, error) {
	list, err := k.dyn.Resource(associationGVR).List(ctx, metav1.ListOptions{
		LabelSelector: fmt.Sprintf("oci.oraclecloud.com/pod-namespace=%s,oci.oraclecloud.com/pod-name=%s", namespace, podName),
	})
	if err != nil {
		return nil, err
	}
	var out []*Association
	for i := range list.Items {
		assoc := associationFromObject(&list.Items[i])
		if assoc.ContainerID == containerID && assoc.InterfaceName == ifName {
			out = append(out, assoc)
		}
	}
	return out, nil
}

func podFromKube(p *corev1.Pod) *Pod {
	return &Pod{
		Namespace:   p.Namespace,
		Name:        p.Name,
		UID:         string(p.UID),
		NodeName:    p.Spec.NodeName,
		Annotations: p.Annotations,
	}
}

func ownedByNode(obj *unstructured.Unstructured, nodeName string) bool {
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Kind == "Node" && owner.Name == nodeName {
			return true
		}
	}
	return false
}

func vnicIDFromNPN(item *unstructured.Unstructured, podIP string) (string, error) {
	vnics, _, _ := unstructured.NestedSlice(item.Object, "status", "vnics")
	for _, raw := range vnics {
		vnic, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		if !vnicContainsPodIP(vnic, podIP) {
			continue
		}
		vnicID, _ := vnic["vnicId"].(string)
		if vnicID == "" {
			return "", fmt.Errorf("native pod network %s has matching pod IP %s but empty vnicId", item.GetName(), podIP)
		}
		return vnicID, nil
	}
	return "", ErrNotFound
}

func vnicContainsPodIP(vnic map[string]interface{}, podIP string) bool {
	if addresses, ok := vnic["addresses"].([]interface{}); ok {
		for _, raw := range addresses {
			if raw == podIP {
				return true
			}
		}
	}
	if podAddresses, ok := vnic["podAddresses"].([]interface{}); ok {
		for _, raw := range podAddresses {
			entry, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			if entry["v4"] == podIP {
				return true
			}
		}
	}
	return false
}

func associationToObject(a *Association) *unstructured.Unstructured {
	labels := map[string]string{
		"oci.oraclecloud.com/pod-namespace": a.PodNamespace,
		"oci.oraclecloud.com/pod-name":      a.PodName,
		"oci.oraclecloud.com/node-name":     a.NodeName,
	}
	obj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": crdGroup + "/" + crdVersion,
			"kind":       "PodPublicIPAssociation",
			"metadata": map[string]interface{}{
				"name":   a.Name,
				"labels": labels,
			},
			"spec": map[string]interface{}{
				"podNamespace":        a.PodNamespace,
				"podName":             a.PodName,
				"podUID":              a.PodUID,
				"nodeName":            a.NodeName,
				"containerID":         a.ContainerID,
				"interfaceName":       a.InterfaceName,
				"privateIP":           a.PrivateIP,
				"privateIPID":         a.PrivateIPID,
				"privateRouteTableID": a.PrivateRouteTableID,
				"publicRouteTableID":  a.PublicRouteTableID,
			},
			"status": map[string]interface{}{
				"phase":           a.Phase,
				"reason":          a.Reason,
				"publicIPID":      a.PublicIPID,
				"publicIPAddress": a.PublicIPAddress,
				"cleanupAttempts": a.CleanupAttempts,
				"createdAt":       a.CreatedAt.Format(time.RFC3339),
				"updatedAt":       a.UpdatedAt.Format(time.RFC3339),
			},
		},
	}
	return obj
}

func associationFromObject(obj *unstructured.Unstructured) *Association {
	spec := obj.Object["spec"].(map[string]interface{})
	status, _ := obj.Object["status"].(map[string]interface{})
	createdAt := parseTime(getString(status, "createdAt"))
	if createdAt.IsZero() {
		createdAt = obj.GetCreationTimestamp().Time.UTC()
	}
	return &Association{
		Name:                obj.GetName(),
		PodNamespace:        getString(spec, "podNamespace"),
		PodName:             getString(spec, "podName"),
		PodUID:              getString(spec, "podUID"),
		NodeName:            getString(spec, "nodeName"),
		ContainerID:         getString(spec, "containerID"),
		InterfaceName:       getString(spec, "interfaceName"),
		PrivateIP:           getString(spec, "privateIP"),
		PrivateIPID:         getString(spec, "privateIPID"),
		PrivateRouteTableID: getString(spec, "privateRouteTableID"),
		PublicRouteTableID:  getString(spec, "publicRouteTableID"),
		PublicIPID:          getString(status, "publicIPID"),
		PublicIPAddress:     getString(status, "publicIPAddress"),
		Phase:               getString(status, "phase"),
		Reason:              getString(status, "reason"),
		CleanupAttempts:     getInt64(status, "cleanupAttempts"),
		CreatedAt:           createdAt,
		UpdatedAt:           parseTime(getString(status, "updatedAt")),
	}
}

func getString(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

func getInt64(m map[string]interface{}, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case float64:
		return int64(v)
	default:
		return 0
	}
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
