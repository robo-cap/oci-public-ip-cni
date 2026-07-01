# OCI Public IP CNI Helm Chart

This chart installs the OCI public IP CNI wrapper, its CRD, Kubernetes RBAC,
the per-node installer DaemonSet, and the cluster-scoped cleanup controller.

## Prerequisites

- The cluster must use OCI Native Pod Networking / OCI Native CNI / NPN.
- Pods that request public IPs must receive secondary private IPs from a public
  subnet.
- `oci.publicRouteTableId` should point to a route table that sends internet
  traffic through an Internet Gateway.
- `oci.privateRouteTableId` should point to the normal/default route table used
  when no public IP is mapped.

## Install

```sh
helm install oci-public-ip-cni ./charts/oci-public-ip-cni \
  --namespace kube-system \
  --set oci.compartmentId=ocid1.compartment... \
  --set oci.privateRouteTableId=ocid1.routetable...private \
  --set oci.publicRouteTableId=ocid1.routetable...public
```

If using a public IP pool:

```sh
--set oci.publicIpPoolId=ocid1.publicippool...
```

## Required Values

| Value | Description |
| --- | --- |
| `oci.compartmentId` | Compartment where reserved public IPs are created. |
| `oci.privateRouteTableId` | Route table restored on CNI `DEL` and cleanup. |
| `oci.publicRouteTableId` | Route table assigned before the public IP is created. |

## Common Values

| Value | Default |
| --- | --- |
| `image.repository` | `docker.io/robocap/oci-public-ip-cni` |
| `image.tag` | `latest` |
| `oci.authType` | `instance_principal` |
| `oci.publicIpPoolId` | empty |
| `cni.enabledAnnotation` | `oci.oraclecloud.com/public-ip` |
| `controller.replicas` | `1` |
| `controller.leaderElection` | `true` |
| `controller.reconcileInterval` | `30s` |
| `installer.installPaths.configDst` | `/host/etc/cni/net.d/10-oci.conflist` |

CRDs are installed from `crds/` and are not templated by Helm. The chart keeps
the API group `oci.oraclecloud.com`, serves `v1alpha1` for compatibility, and
uses `v1beta1` as the storage version.
