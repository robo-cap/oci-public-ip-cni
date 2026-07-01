package plugin

import (
	"encoding/json"
	"fmt"
	"net"
	"time"

	cnitypes "github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/containernetworking/cni/pkg/version"
)

const (
	defaultEnabledAnnotation = "oci.oraclecloud.com/public-ip"
	defaultPollInterval      = 2 * time.Second
	defaultWaitTimeout       = 120 * time.Second
)

type NetConf struct {
	cnitypes.NetConf
	RuntimeConfig *RuntimeConfig `json:"runtimeConfig,omitempty"`

	EnabledAnnotation string `json:"enabledAnnotation,omitempty"`
	CompartmentID     string `json:"compartmentId"`
	PrivateRouteTable string `json:"privateRouteTableId"`
	PublicRouteTable  string `json:"publicRouteTableId"`
	PublicIPPoolID    string `json:"publicIpPoolId,omitempty"`
	ClusterID         string `json:"clusterId,omitempty"`
	KubeconfigPath    string `json:"kubeconfigPath,omitempty"`
	OCIAuthType       string `json:"ociAuthType,omitempty"`
	WaitTimeoutSec    int    `json:"waitTimeoutSeconds,omitempty"`
	PollIntervalSec   int    `json:"pollIntervalSeconds,omitempty"`
}

type RuntimeConfig struct {
	PublicIP *RuntimePublicIP `json:"publicIP,omitempty"`
}

type RuntimePublicIP struct {
	Enabled *bool `json:"enabled,omitempty"`
}

type PodRef struct {
	Namespace string
	Name      string
	UID       string
}

func LoadNetConf(stdin []byte) (*NetConf, error) {
	conf := &NetConf{}
	if err := json.Unmarshal(stdin, conf); err != nil {
		return nil, fmt.Errorf("parse CNI config: %w", err)
	}
	if conf.EnabledAnnotation == "" {
		conf.EnabledAnnotation = defaultEnabledAnnotation
	}
	if conf.WaitTimeoutSec == 0 {
		conf.WaitTimeoutSec = int(defaultWaitTimeout.Seconds())
	}
	if conf.PollIntervalSec == 0 {
		conf.PollIntervalSec = int(defaultPollInterval.Seconds())
	}
	if conf.KubeconfigPath == "" {
		conf.KubeconfigPath = "/etc/oci-public-ip/kubeconfig"
	}
	if conf.OCIAuthType == "" {
		conf.OCIAuthType = "instance_principal"
	}
	if conf.CompartmentID == "" {
		return nil, fmt.Errorf("compartmentId is required")
	}
	if conf.PrivateRouteTable == "" {
		return nil, fmt.Errorf("privateRouteTableId is required")
	}
	if conf.PublicRouteTable == "" {
		return nil, fmt.Errorf("publicRouteTableId is required")
	}
	if conf.RawPrevResult != nil {
		if err := version.ParsePrevResult(&conf.NetConf); err != nil {
			return nil, fmt.Errorf("parse prevResult: %w", err)
		}
		prev, err := current.NewResultFromResult(conf.PrevResult)
		if err != nil {
			return nil, fmt.Errorf("parse prevResult: %w", err)
		}
		conf.PrevResult = prev
	}
	return conf, nil
}

func (c *NetConf) waitTimeout() time.Duration {
	return time.Duration(c.WaitTimeoutSec) * time.Second
}

func (c *NetConf) pollInterval() time.Duration {
	return time.Duration(c.PollIntervalSec) * time.Second
}

func PodIPFromPrevResult(conf *NetConf) (net.IP, error) {
	res, ok := conf.PrevResult.(*current.Result)
	if !ok {
		return nil, fmt.Errorf("prevResult has unexpected type %T", conf.PrevResult)
	}
	for _, ipConf := range res.IPs {
		if ipConf == nil {
			continue
		}
		ip := ipConf.Address.IP
		if ip.To4() != nil {
			return ip, nil
		}
	}
	return nil, fmt.Errorf("prevResult does not contain an IPv4 pod address")
}
