package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

var ErrNotFound = errors.New("not found")
var ErrConflict = errors.New("conflict")

const (
	PhasePending         = "Pending"
	PhaseRouteUpdated    = "RouteUpdated"
	PhasePublicIPCreated = "PublicIPCreated"
	PhaseReady           = "Ready"
	PhaseFailed          = "Failed"
	PhaseCleanupFailed   = "CleanupFailed"
	PhaseReleased        = "Released"
)

type Pod struct {
	Namespace   string
	Name        string
	UID         string
	NodeName    string
	Annotations map[string]string
}

type PrivateIP struct {
	ID           string
	IPAddress    string
	RouteTableID string
}

type PublicIP struct {
	ID          string
	Address     string
	PrivateIPID string
	State       string
}

type CreatePublicIPRequest struct {
	CompartmentID  string
	PrivateIPID    string
	PublicIPPoolID string
	DisplayName    string
	Tags           map[string]string
}

type Association struct {
	Name                string
	PodNamespace        string
	PodName             string
	PodUID              string
	NodeName            string
	ContainerID         string
	InterfaceName       string
	PrivateIP           string
	PrivateIPID         string
	PrivateRouteTableID string
	PublicRouteTableID  string
	PublicIPID          string
	PublicIPAddress     string
	Phase               string
	Reason              string
	CleanupAttempts     int64
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type Kubernetes interface {
	GetPod(ctx context.Context, namespace, name string) (*Pod, error)
	GetPodVNICID(ctx context.Context, nodeName, podIP string) (string, error)
	ListAssociations(ctx context.Context) ([]*Association, error)
	ListAssociationsForNode(ctx context.Context, nodeName string) ([]*Association, error)
	GetAssociation(ctx context.Context, name string) (*Association, error)
	CreateAssociation(ctx context.Context, assoc *Association) error
	UpdateAssociationStatus(ctx context.Context, name, phase, publicIPID, publicIPAddress, reason string) error
	DeleteAssociation(ctx context.Context, name string) error
	ListAssociationsForContainer(ctx context.Context, namespace, podName, containerID, ifName string) ([]*Association, error)
}

type OCI interface {
	FindPrivateIP(ctx context.Context, vnicID, ipAddress string) (*PrivateIP, error)
	GetPrivateIP(ctx context.Context, privateIPID string) (*PrivateIP, error)
	UpdatePrivateIPRouteTable(ctx context.Context, privateIPID, routeTableID string) error
	GetPublicIPByPrivateIP(ctx context.Context, privateIPID string) (*PublicIP, error)
	CreateReservedPublicIP(ctx context.Context, req CreatePublicIPRequest) (*PublicIP, error)
	WaitPublicIPAssigned(ctx context.Context, publicIPID, privateIPID string, timeout, interval time.Duration) (*PublicIP, error)
	DeletePublicIP(ctx context.Context, publicIPID string) error
}

type RetryConfig struct {
	Attempts int
	Initial  time.Duration
	Max      time.Duration
}

func DNS1123Hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "ppi-" + hex.EncodeToString(sum[:])[:48]
}

func isNotFoundMessage(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "notfound") || strings.Contains(m, "not found") || strings.Contains(m, "404")
}
