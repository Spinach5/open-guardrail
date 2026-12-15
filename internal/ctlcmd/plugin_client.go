package ctlcmd

import (
	"context"
	"fmt"
	"time"

	contract "github.com/alibaba/open-guardrail/api/openapi"
)

// PluginClient reuses the core CLI's transport, response bounds, anonymous
// compatibility negotiation and redacted errors. Plugins own domain mapping.
type PluginClient struct{ client *apiClient }

func NewPluginClient(ctx context.Context, server string, responseLimit int64) (*PluginClient, error) {
	if responseLimit <= 0 {
		return nil, usageError("response limit must be positive")
	}
	client, err := newAPIClient(server, "", 10*time.Second, responseLimit, true)
	if err != nil {
		return nil, err
	}
	if err := client.ensureCompatible(ctx); err != nil {
		return nil, err
	}
	return &PluginClient{client: client}, nil
}

func (c *PluginClient) API() *contract.ClientWithResponses { return c.client.generated }

// Check also enforces each operation's exact success status, so an unexpected
// 2xx response cannot be mistaken for a completed mutation.
func (c *PluginClient) Check(result response, operation string, uncertain bool, statuses ...int) error {
	if err := validateResponse(result, c.client.maxResponseBytes, operation, uncertain); err != nil {
		return err
	}
	for _, status := range statuses {
		if result.StatusCode() == status {
			return nil
		}
	}
	return internalError(fmt.Sprintf("%s returned unexpected HTTP %d", operation, result.StatusCode()))
}
