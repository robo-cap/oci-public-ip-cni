package plugin

import (
	"context"
	"sync"
	"time"
)

type fakeKube struct {
	mu                    sync.Mutex
	pod                   *Pod
	assocs                map[string]*Association
	deleted               []string
	getAssociationMisses  int
	updateStatusCallCount int
}

func newFakeKube(pod *Pod) *fakeKube {
	return &fakeKube{pod: pod, assocs: map[string]*Association{}}
}

func (f *fakeKube) GetPod(ctx context.Context, namespace, name string) (*Pod, error) {
	if f.pod == nil || f.pod.Namespace != namespace || f.pod.Name != name {
		return nil, ErrNotFound
	}
	return f.pod, nil
}

func (f *fakeKube) GetPodVNICID(ctx context.Context, nodeName, podIP string) (string, error) {
	return "vnic1", nil
}

func (f *fakeKube) ListAssociations(ctx context.Context) ([]*Association, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Association
	for _, a := range f.assocs {
		cp := *a
		out = append(out, &cp)
	}
	return out, nil
}

func (f *fakeKube) ListAssociationsForNode(ctx context.Context, nodeName string) ([]*Association, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Association
	for _, a := range f.assocs {
		if a.NodeName == nodeName {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeKube) GetAssociation(ctx context.Context, name string) (*Association, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getAssociationMisses > 0 {
		f.getAssociationMisses--
		return nil, ErrNotFound
	}
	a, ok := f.assocs[name]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *a
	return &cp, nil
}

func (f *fakeKube) CreateAssociation(ctx context.Context, assoc *Association) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.assocs[assoc.Name]; ok {
		return ErrConflict
	}
	cp := *assoc
	f.assocs[assoc.Name] = &cp
	return nil
}

func (f *fakeKube) UpdateAssociationStatus(ctx context.Context, name, phase, publicIPID, publicIPAddress, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assocs[name]
	if !ok {
		return ErrNotFound
	}
	f.updateStatusCallCount++
	a.Phase = phase
	a.PublicIPID = publicIPID
	a.PublicIPAddress = publicIPAddress
	a.Reason = reason
	if phase == PhaseCleanupFailed {
		a.CleanupAttempts++
	} else if phase == PhaseReleased || phase == PhaseReady {
		a.CleanupAttempts = 0
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	a.UpdatedAt = time.Now().UTC()
	return nil
}

func (f *fakeKube) DeleteAssociation(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.assocs, name)
	f.deleted = append(f.deleted, name)
	return nil
}

func (f *fakeKube) ListAssociationsForContainer(ctx context.Context, namespace, podName, containerID, ifName string) ([]*Association, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*Association
	for _, a := range f.assocs {
		if a.PodNamespace == namespace && a.PodName == podName && a.ContainerID == containerID && a.InterfaceName == ifName {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}

type fakeOCI struct {
	privateIP                *PrivateIP
	publicIP                 *PublicIP
	routeTable               string
	createErr                error
	waitErr                  error
	updateRouteErr           error
	updateRouteErrAfterCalls int
	updateRouteCalls         int
	deleteErr                error
	deletedPublicIPIDs       []string
}

func (f *fakeOCI) FindPrivateIP(ctx context.Context, vnicID, ipAddress string) (*PrivateIP, error) {
	if f.privateIP == nil || f.privateIP.IPAddress != ipAddress {
		return nil, ErrNotFound
	}
	cp := *f.privateIP
	return &cp, nil
}

func (f *fakeOCI) GetPrivateIP(ctx context.Context, privateIPID string) (*PrivateIP, error) {
	if f.privateIP == nil || f.privateIP.ID != privateIPID {
		return nil, ErrNotFound
	}
	cp := *f.privateIP
	if f.routeTable != "" {
		cp.RouteTableID = f.routeTable
	}
	return &cp, nil
}

func (f *fakeOCI) UpdatePrivateIPRouteTable(ctx context.Context, privateIPID, routeTableID string) error {
	f.updateRouteCalls++
	if f.updateRouteErr != nil && (f.updateRouteErrAfterCalls == 0 || f.updateRouteCalls > f.updateRouteErrAfterCalls) {
		return f.updateRouteErr
	}
	f.routeTable = routeTableID
	return nil
}

func (f *fakeOCI) GetPublicIPByPrivateIP(ctx context.Context, privateIPID string) (*PublicIP, error) {
	if f.publicIP == nil || f.publicIP.PrivateIPID != privateIPID {
		return nil, ErrNotFound
	}
	cp := *f.publicIP
	return &cp, nil
}

func (f *fakeOCI) CreateReservedPublicIP(ctx context.Context, req CreatePublicIPRequest) (*PublicIP, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.publicIP = &PublicIP{ID: "pub1", Address: "203.0.113.10", PrivateIPID: req.PrivateIPID, State: "ASSIGNING"}
	cp := *f.publicIP
	return &cp, nil
}

func (f *fakeOCI) WaitPublicIPAssigned(ctx context.Context, publicIPID, privateIPID string, timeout, interval time.Duration) (*PublicIP, error) {
	if f.waitErr != nil {
		return nil, f.waitErr
	}
	if f.publicIP == nil {
		return nil, ErrNotFound
	}
	f.publicIP.State = "ASSIGNED"
	cp := *f.publicIP
	return &cp, nil
}

func (f *fakeOCI) DeletePublicIP(ctx context.Context, publicIPID string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedPublicIPIDs = append(f.deletedPublicIPIDs, publicIPID)
	f.publicIP = nil
	return nil
}
