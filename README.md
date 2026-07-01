# OCI Public IP CNI Wrapper

`oci-public-ip` is a chained CNI plugin for OCI VCN native pod networking. It
works only with OCI Native Pod Networking, also called the OCI Native CNI or
NPN. For pods annotated with `oci.oraclecloud.com/public-ip: "true"`, it
associates a reserved OCI public IP to the pod's secondary private IP and
switches that private IP to a configured public route table before CNI `ADD`
returns.

The plugin is intended to run after OCI's `oci-ipvlan` and `oci-ptp` plugins.
It stores ownership in the `PodPublicIPAssociation` CRD so CNI retries and
`DEL` cleanup are idempotent.

## Compatibility

This project requires OCI Native Pod Networking. It discovers the pod VNIC by
reading OCI `NativePodNetwork` objects (`nativepodnetworks.oci.oraclecloud.com`)
and then matching the pod IP to a secondary private IP on that VNIC.

It is not compatible with non-NPN OCI CNI modes or third-party CNIs that do not
create OCI `NativePodNetwork` objects for pods.

## Prerequisites

- The cluster must use OCI Native Pod Networking / OCI Native CNI / NPN.
- Pods that request public IPs must receive secondary private IPs from a public
  subnet. The plugin can attach a reserved public IP and switch the private IP's
  `routeTableId`, but the underlying subnet must be suitable for public
  internet routing.
- The configured public route table must route through an Internet Gateway, and
  the configured private route table should represent the normal/default pod
  routing state used after cleanup.

## Build

```sh
make test
make image push IMAGE=docker.io/robocap/oci-public-ip-cni:latest
```

## Deploy

Before installing, confirm the cluster is using OCI Native Pod Networking and
that `nativepodnetworks.oci.oraclecloud.com` resources exist.

### Helm

The preferred install path is the Helm chart:

```sh
helm install oci-public-ip-cni ./charts/oci-public-ip-cni \
  --namespace kube-system \
  --set oci.compartmentId=ocid1.compartment... \
  --set oci.privateRouteTableId=ocid1.routetable...private \
  --set oci.publicRouteTableId=ocid1.routetable...public
```

Set `oci.publicIpPoolId` if public IPs must come from a specific reserved
public IP pool.

The published image is `FROM scratch` and intentionally does not include a CA
certificate bundle. By default, the Helm chart mounts the node's
`/etc/ssl/certs` into the controller so OCI SDK HTTPS calls can validate OCI
certificates. If your node OS uses a different trust-store path, set
`controller.hostCACerts.hostPath` and `controller.hostCACerts.mountPath`.

### Raw Manifests

Edit `deploy/configmap.yaml` and set:

- `compartmentId`
- `privateRouteTableId`
- `publicRouteTableId`
- optionally `publicIpPoolId`

Then apply:

```sh
kubectl apply -f deploy/crd.yaml
kubectl apply -f deploy/rbac.yaml
kubectl apply -f deploy/configmap.yaml
kubectl apply -f deploy/daemonset.yaml
kubectl apply -f deploy/controller.yaml
```

The DaemonSet runs on every Linux node, copies `oci-public-ip` to
`/opt/cni/bin`, and installs the chained CNI config into `/etc/cni/net.d`.

## OCI IAM Permissions

The OCI credentials used by the plugin are selected by `ociAuthType`.
For OKE nodes, the intended production mode is `instance_principal`, so the
node instances must be in an OCI dynamic group with permission to manage the
pod secondary private IPs and reserved public IPs.

The plugin performs these OCI VCN API operations:

- `ListPrivateIps` to find the pod secondary private IP on the pod VNIC
- `GetPrivateIp` during CNI `CHECK`
- `UpdatePrivateIp` to switch the private IP between the public and private
  route tables by updating the private IP's `routeTableId`
- `GetPublicIpByPrivateIpId` to detect an existing public IP on retries
- `CreatePublicIp` with `lifetime=RESERVED` and `privateIpId=<pod-private-ip>`
- `GetPublicIp` while waiting for the reserved public IP to become `ASSIGNED`
- `DeletePublicIp` during CNI `DEL` and controller cleanup

The baseline OCI IAM policy is:

```text
Allow dynamic-group <node-dynamic-group> to manage private-ips in compartment <private-ip-compartment>
Allow dynamic-group <node-dynamic-group> to manage public-ips in compartment <public-ip-compartment>
```

Use the compartment containing the pod VNIC secondary private IPs for
`<private-ip-compartment>`. Use the compartment configured as `compartmentId`
for `<public-ip-compartment>`, because that is where the plugin creates the
reserved public IPs.

If both resources are in the same compartment:

```text
Allow dynamic-group <node-dynamic-group> to manage private-ips in compartment <network-compartment>
Allow dynamic-group <node-dynamic-group> to manage public-ips in compartment <network-compartment>
```

If `publicIpPoolId` is configured and the pool is in a separate compartment,
also grant access to that public IP pool:

```text
Allow dynamic-group <node-dynamic-group> to use public-ip-pools in compartment <pool-compartment>
```

If your tenancy or policy style does not allow the narrow resource types above,
the broader fallback is:

```text
Allow dynamic-group <node-dynamic-group> to manage virtual-network-family in compartment <network-compartment>
```

That broader grant should be avoided unless the narrower `private-ips`,
`public-ips`, and optional `public-ip-pools` grants do not work in your
environment.

The plugin does not create, delete, or update route table resources. It only
sets the private IP's `routeTableId` to one of the route table OCIDs provided in
the CNI config.

### Dynamic Group Example

For instance-principal auth, create a dynamic group that matches the worker
instances. Example matching all instances in a compartment:

```text
ALL {instance.compartment.id = '<worker-node-compartment-ocid>'}
```

Then apply the policy statements above to that dynamic group.

### Optional Permission Narrowing

OCI IAM supports permission-level conditions in policies. If you need a tighter
policy than `manage private-ips` and `manage public-ips`, validate it in a test
cluster against the API operations listed above before production. The required
effective permissions are read/update on private IPs, read/create/delete on
reserved public IPs, and use of the configured public IP pool when one is set.

## Kubernetes RBAC

`deploy/rbac.yaml` contains the Kubernetes permissions for the service account
used by the host-side CNI kubeconfig and the controller. Those permissions are
separate from OCI IAM.
