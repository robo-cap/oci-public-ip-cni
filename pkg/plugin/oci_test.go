package plugin

import (
	"errors"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

func TestPrivateIPFromOCI(t *testing.T) {
	item := core.PrivateIp{
		Id:           common.String("priv1"),
		IpAddress:    common.String("10.0.0.10"),
		RouteTableId: common.String("rt-public"),
	}
	got := privateIPFromOCI(item)
	if got.ID != "priv1" || got.IPAddress != "10.0.0.10" || got.RouteTableID != "rt-public" {
		t.Fatalf("privateIPFromOCI = %#v", got)
	}
}

func TestPublicIPFromOCI(t *testing.T) {
	item := core.PublicIp{
		Id:             common.String("pub1"),
		IpAddress:      common.String("203.0.113.10"),
		PrivateIpId:    common.String("priv1"),
		LifecycleState: core.PublicIpLifecycleStateAssigned,
	}
	got := publicIPFromOCI(item)
	if got.ID != "pub1" || got.Address != "203.0.113.10" || got.PrivateIPID != "priv1" || got.State != "ASSIGNED" {
		t.Fatalf("publicIPFromOCI = %#v", got)
	}
}

func TestNormalizeOCIErrorMapsServiceNotFound(t *testing.T) {
	err := normalizeOCIError(testServiceError{status: 404, code: "NotAuthorizedOrNotFound"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("normalizeOCIError = %v, want ErrNotFound", err)
	}
}

func TestNormalizeOCIErrorAllowsNil(t *testing.T) {
	if err := normalizeOCIError(nil); err != nil {
		t.Fatalf("normalizeOCIError(nil) = %v", err)
	}
}

func TestNormalizeOCIErrorPreservesServiceError(t *testing.T) {
	input := testServiceError{status: 500, code: "InternalError"}
	err := normalizeOCIError(input)
	if !errors.Is(err, input) {
		t.Fatalf("normalizeOCIError = %v, want original service error", err)
	}
}

func TestNormalizeOCIErrorMapsFallbackNotFoundMessage(t *testing.T) {
	err := normalizeOCIError(errors.New("404 not found"))
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("normalizeOCIError = %v, want ErrNotFound", err)
	}
}

type testServiceError struct {
	status int
	code   string
}

func (e testServiceError) Error() string {
	return e.code
}

func (e testServiceError) GetHTTPStatusCode() int {
	return e.status
}

func (e testServiceError) GetMessage() string {
	return e.code
}

func (e testServiceError) GetCode() string {
	return e.code
}

func (e testServiceError) GetOpcRequestID() string {
	return "request1"
}
