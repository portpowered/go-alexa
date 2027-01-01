// Package alexa provides the main client for interacting with Alexa services.
// This file defines the Client interface for dependency injection and testing.
package alexa

import (
	"context"
	"net/http"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

// Connection represents a bidirectional event connection to the Alexa API.
type Connection interface {
	Receive() (*alexaapimodels.Event, error)
	Close() error
}

// EventStreamInterface is implemented by a session-owned independent event
// connection object that can post events and receive directives.
type EventStreamInterface interface {
	SendEvent(ctx context.Context, req alexaapimodels.SendEventRequest) (*alexaapimodels.SendEventResponse, error)
	Receive() (*alexaapimodels.Event, error)
	NextDirective(ctx context.Context) (*alexaapimodels.Directive, error)
	Close() error
}

// LiveViewSessionInterface is implemented by an independent live-view
// signaling session created from an account Session.
type LiveViewSessionInterface interface {
	NextDirective(ctx context.Context) (*alexaapimodels.Directive, error)
	ProcessDirective(ctx context.Context, directive alexaapimodels.Directive) error
	SendOffer(ctx context.Context, offer alexaapimodels.RTCSessionDescription) error
	SendFirstFrameRendered(ctx context.Context, req alexaapimodels.FirstFrameRenderedRequest) error
	RequestStop(ctx context.Context) error
	SessionID() string
	Close() error
}

var (
	_ EventStreamInterface     = (*EventStream)(nil)
	_ LiveViewSessionInterface = (*LiveViewSession)(nil)
)

// SessionInterface defines the account-scoped Alexa API operations.
//
//nolint:interfacebloat // This compatibility facade preserves the existing public session contract.
type SessionInterface interface {
	// ListEndpoints retrieves all endpoints by joining GraphQL endpoint data
	// with endpointV2 data using a left outer join on DMSIdentifier.
	// The query parameter can specify filters and which optional fields to include
	// (states, capabilities, features). When States is true in IncludeFields,
	// the function will retrieve endpoints with detailed property states.
	ListEndpoints(
		ctx context.Context,
		q alexaapimodels.EndpointQuery,
	) (*alexaapimodels.UnifiedEndpointListResponse, error)

	// Control provides a unified interface for all control operations.
	// It dispatches to the appropriate control method based on the namespace and name in the request.
	// All control operations are async fire-and-forget, meaning that we don't wait for a confirmation of success.
	Control(ctx context.Context, req alexaapimodels.ControlRequest) (*alexaapimodels.ControlResponse, error)

	// ConnectEvents establishes an HTTP/2 connection for receiving events
	// Note that no events will be received to the connect events endpoint unless a subscription has been created.
	ConnectEvents(ctx context.Context) (*HTTP2Connection, error)

	// OpenEventStream opens an independent session-owned HTTP/2 event stream.
	OpenEventStream(ctx context.Context) (*EventStream, error)

	// SendEvent posts one AVS event through a short-lived session-owned connection.
	SendEvent(ctx context.Context, req alexaapimodels.SendEventRequest) (*alexaapimodels.SendEventResponse, error)

	// PublishViewerCapabilities publishes this device's viewer capability document.
	PublishViewerCapabilities(ctx context.Context, caps alexaapimodels.ViewerCapabilities) error

	// NewLiveViewSession opens an independent live-view signaling session.
	NewLiveViewSession(ctx context.Context, req alexaapimodels.LiveViewStartRequest) (*LiveViewSession, error)

	// RequestEndpointQualityOfService activates cloud side polling of endpoint states, so that when you query data
	// cloud side, the data will exist. As of right now, the data is not guaranteed to be correct if you query cloud
	// side. This helps to make cloud side data more reliable
	// And reflect what is the state on the physical endpoint.
	RequestEndpointQualityOfService(
		ctx context.Context,
		req alexaapimodels.QualityOfServiceRequest,
	) (*alexaapimodels.QualityOfServiceResponse, error)

	// Subscribe subscribes to endpoint events,
	// the events will be published to the connection object you create via the connect events method.
	Subscribe(ctx context.Context, req alexaapimodels.SubscribeRequest) (*alexaapimodels.SubscribeResponse, error)

	// RefreshAccessToken explicitly refreshes a token and returns it without replacing session credentials.
	RefreshAccessToken(
		ctx context.Context,
		config alexaapimodels.DeviceRegistrationConfig,
	) (*alexaapimodels.TokenRefreshResponse, error)
	// ExchangeRefreshTokenForCookies explicitly exchanges a token and returns cookies for caller storage.
	ExchangeRefreshTokenForCookies(ctx context.Context, domain string) (map[string]*http.Cookie, error)
	// GetCSRFToken explicitly retrieves and returns a CSRF token.
	GetCSRFToken(ctx context.Context) (string, error)

	// GetUserInfo retrieves user information from the /api/users/me endpoint.
	// The request parameter can specify optional platform, version, and CSRF token.
	GetUserInfo(ctx context.Context, req alexaapimodels.UserInfoRequest) (*alexaapimodels.UserInfo, error)

	// GetPlayerState retrieves the current player state for an endpoint.
	// This returns information about the currently playing media, including state, title, artist, etc.
	// Note that this is not supported by spotify, and only seemingly works with amazon music.
	GetPlayerState(
		ctx context.Context,
		req alexaapimodels.PlayerStateRequest,
	) (*alexaapimodels.PlayerStateResponse, error)

	// Close closes the client and all connections
	Close() error
}

// ClientInterface is retained as an alias for existing consumers.
// Deprecated: use SessionInterface; API operations now belong to an account session.
type ClientInterface = SessionInterface

// Ensure Session implements SessionInterface at compile time.
var _ SessionInterface = (*Session)(nil)
