package plugin

import (
	"context"
	"fmt"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/common/auth"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type OCIClient struct {
	vcn core.VirtualNetworkClient
}

func NewOCIClient(authType string) (*OCIClient, error) {
	provider := common.DefaultConfigProvider()
	if authType == "instance_principal" {
		var err error
		provider, err = auth.InstancePrincipalConfigurationProvider()
		if err != nil {
			return nil, fmt.Errorf("create OCI instance principal provider: %w", err)
		}
	}
	client, err := core.NewVirtualNetworkClientWithConfigurationProvider(provider)
	if err != nil {
		return nil, fmt.Errorf("create OCI virtual network client: %w", err)
	}
	return &OCIClient{vcn: client}, nil
}

func (c *OCIClient) FindPrivateIP(ctx context.Context, vnicID, ipAddress string) (*PrivateIP, error) {
	resp, err := retryValue(ctx, defaultRetry, func() (core.ListPrivateIpsResponse, error) {
		resp, err := c.vcn.ListPrivateIps(ctx, core.ListPrivateIpsRequest{
			VnicId:          common.String(vnicID),
			RequestMetadata: noRetryRequestMetadata(),
		})
		return resp, normalizeOCIError(err)
	})
	if err != nil {
		return nil, err
	}
	for _, item := range resp.Items {
		if item.IpAddress != nil && *item.IpAddress == ipAddress {
			return privateIPFromOCI(item), nil
		}
	}
	return nil, ErrNotFound
}

func (c *OCIClient) GetPrivateIP(ctx context.Context, privateIPID string) (*PrivateIP, error) {
	resp, err := retryValue(ctx, defaultRetry, func() (core.GetPrivateIpResponse, error) {
		resp, err := c.vcn.GetPrivateIp(ctx, core.GetPrivateIpRequest{
			PrivateIpId:     common.String(privateIPID),
			RequestMetadata: noRetryRequestMetadata(),
		})
		return resp, normalizeOCIError(err)
	})
	if err != nil {
		return nil, err
	}
	return privateIPFromOCI(resp.PrivateIp), nil
}

func (c *OCIClient) UpdatePrivateIPRouteTable(ctx context.Context, privateIPID, routeTableID string) error {
	return retry(ctx, defaultRetry, func() error {
		_, err := c.vcn.UpdatePrivateIp(ctx, core.UpdatePrivateIpRequest{
			PrivateIpId: common.String(privateIPID),
			UpdatePrivateIpDetails: core.UpdatePrivateIpDetails{
				RouteTableId: common.String(routeTableID),
			},
			RequestMetadata: noRetryRequestMetadata(),
		})
		return normalizeOCIError(err)
	})
}

func (c *OCIClient) GetPublicIPByPrivateIP(ctx context.Context, privateIPID string) (*PublicIP, error) {
	resp, err := retryValue(ctx, defaultRetry, func() (core.GetPublicIpByPrivateIpIdResponse, error) {
		resp, err := c.vcn.GetPublicIpByPrivateIpId(ctx, core.GetPublicIpByPrivateIpIdRequest{
			GetPublicIpByPrivateIpIdDetails: core.GetPublicIpByPrivateIpIdDetails{
				PrivateIpId: common.String(privateIPID),
			},
			RequestMetadata: noRetryRequestMetadata(),
		})
		return resp, normalizeOCIError(err)
	})
	if err != nil {
		return nil, err
	}
	return publicIPFromOCI(resp.PublicIp), nil
}

func (c *OCIClient) CreateReservedPublicIP(ctx context.Context, req CreatePublicIPRequest) (*PublicIP, error) {
	details := core.CreatePublicIpDetails{
		CompartmentId: common.String(req.CompartmentID),
		Lifetime:      core.CreatePublicIpDetailsLifetimeReserved,
		PrivateIpId:   common.String(req.PrivateIPID),
		DisplayName:   common.String(req.DisplayName),
	}
	if req.PublicIPPoolID != "" {
		details.PublicIpPoolId = common.String(req.PublicIPPoolID)
	}
	if len(req.Tags) > 0 {
		details.FreeformTags = req.Tags
	}
	resp, err := retryValue(ctx, defaultRetry, func() (core.CreatePublicIpResponse, error) {
		resp, err := c.vcn.CreatePublicIp(ctx, core.CreatePublicIpRequest{
			CreatePublicIpDetails: details,
			RequestMetadata:       noRetryRequestMetadata(),
		})
		return resp, normalizeOCIError(err)
	})
	if err != nil {
		return nil, err
	}
	return publicIPFromOCI(resp.PublicIp), nil
}

func (c *OCIClient) WaitPublicIPAssigned(ctx context.Context, publicIPID, privateIPID string, timeout, interval time.Duration) (*PublicIP, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		resp, err := retryValue(ctx, defaultRetry, func() (core.GetPublicIpResponse, error) {
			resp, err := c.vcn.GetPublicIp(ctx, core.GetPublicIpRequest{
				PublicIpId:      common.String(publicIPID),
				RequestMetadata: noRetryRequestMetadata(),
			})
			return resp, normalizeOCIError(err)
		})
		if err != nil {
			return nil, err
		}
		pub := publicIPFromOCI(resp.PublicIp)
		if pub.State == string(core.PublicIpLifecycleStateAssigned) && pub.PrivateIPID == privateIPID {
			return pub, nil
		}
		if pub.State == string(core.PublicIpLifecycleStateAvailable) || pub.State == string(core.PublicIpLifecycleStateTerminated) {
			return nil, fmt.Errorf("public IP %s reached state %s before assigning to private IP %s", publicIPID, pub.State, privateIPID)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c *OCIClient) DeletePublicIP(ctx context.Context, publicIPID string) error {
	return retry(ctx, defaultRetry, func() error {
		_, err := c.vcn.DeletePublicIp(ctx, core.DeletePublicIpRequest{
			PublicIpId:      common.String(publicIPID),
			RequestMetadata: noRetryRequestMetadata(),
		})
		return normalizeOCIError(err)
	})
}

func privateIPFromOCI(item core.PrivateIp) *PrivateIP {
	out := &PrivateIP{}
	if item.Id != nil {
		out.ID = *item.Id
	}
	if item.IpAddress != nil {
		out.IPAddress = *item.IpAddress
	}
	if item.RouteTableId != nil {
		out.RouteTableID = *item.RouteTableId
	}
	return out
}

func publicIPFromOCI(item core.PublicIp) *PublicIP {
	out := &PublicIP{State: string(item.LifecycleState)}
	if item.Id != nil {
		out.ID = *item.Id
	}
	if item.IpAddress != nil {
		out.Address = *item.IpAddress
	}
	if item.PrivateIpId != nil {
		out.PrivateIPID = *item.PrivateIpId
	}
	return out
}

func normalizeOCIError(err error) error {
	if err == nil {
		return nil
	}
	if serviceErr, ok := common.IsServiceError(err); ok {
		if serviceErr.GetHTTPStatusCode() == 404 || serviceErr.GetCode() == "NotAuthorizedOrNotFound" {
			return ErrNotFound
		}
		return err
	}
	if isNotFoundMessage(err.Error()) {
		return ErrNotFound
	}
	return err
}

func noRetryRequestMetadata() common.RequestMetadata {
	policy := common.NoRetryPolicy()
	return common.RequestMetadata{RetryPolicy: &policy}
}
