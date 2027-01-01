package rest

import (
	"context"

	"github.com/portpowered/go-alexa/pkg/internal/apiroutes"
)

// PublishCapabilities replaces the linked device's published AVS viewer
// capability document.
func (c *Client) PublishCapabilities(ctx context.Context, capabilities any) error {
	return c.doJSONRequest(ctx, apiroutes.MethodPublishCapabilities, apiroutes.PathPublishCapabilities, capabilities, nil)
}
